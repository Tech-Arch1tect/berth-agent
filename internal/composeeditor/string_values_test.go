package composeeditor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
	"github.com/tech-arch1tect/berth-agent/types"
)

func TestCommandArgumentsThatLookLikeNumbersStayStrings(t *testing.T) {
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	stacks := t.TempDir()
	stack := filepath.Join(stacks, "demo")
	if err := os.Mkdir(stack, 0o755); err != nil {
		t.Fatal(err)
	}
	composeFile := filepath.Join(stack, "compose.yml")
	if err := os.WriteFile(composeFile, []byte("services:\n  app:\n    image: busybox\n  worker:\n    image: busybox\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	service := NewService(&config.Config{StackLocation: stacks}, logger)

	err = service.UpdateCompose(context.Background(), "demo", ComposeChanges{
		ServiceChanges: map[string]types.ServiceChanges{
			"app":    {Command: &types.CommandConfig{Values: []string{"sleep", "3600"}}, Entrypoint: &types.CommandConfig{Values: []string{"1"}}},
			"worker": {Command: &types.CommandConfig{Values: []string{"sleep", "infinity"}}},
		},
	})
	if err != nil {
		t.Fatalf("numeric-looking arguments were rejected: %v", err)
	}

	written, err := os.ReadFile(composeFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`- "3600"`, `entrypoint: "1"`, "- sleep\n", "- infinity\n"} {
		if !strings.Contains(string(written), want) {
			t.Fatalf("missing %q in:\n%s", want, written)
		}
	}

	if err := service.UpdateCompose(context.Background(), "demo", ComposeChanges{
		ServiceChanges: map[string]types.ServiceChanges{"app": {Command: &types.CommandConfig{Values: []string{"3600"}}}},
	}); err != nil {
		t.Fatalf("a single numeric-looking command was rejected: %v", err)
	}
}
