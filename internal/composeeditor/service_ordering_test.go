package composeeditor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
	"github.com/tech-arch1tect/berth-agent/types"
)

func TestDependsOnHealthcheckAndInitAreSetAndRemoved(t *testing.T) {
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
	original := "services:\n  db:\n    image: postgres\n  app:\n    image: nginx\n"
	if err := os.WriteFile(composeFile, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	service := NewService(&config.Config{StackLocation: stacks}, logger)

	apply := func(body string) string {
		t.Helper()
		var changes types.ServiceChanges
		if err := json.Unmarshal([]byte(body), &changes); err != nil {
			t.Fatal(err)
		}
		forwarded, _ := json.Marshal(changes)
		var atAgent types.ServiceChanges
		if err := json.Unmarshal(forwarded, &atAgent); err != nil {
			t.Fatal(err)
		}
		if err := service.UpdateCompose(context.Background(), "demo", ComposeChanges{
			ServiceChanges: map[string]types.ServiceChanges{"app": atAgent},
		}); err != nil {
			t.Fatal(err)
		}
		written, err := os.ReadFile(composeFile)
		if err != nil {
			t.Fatal(err)
		}
		_, app, _ := strings.Cut(string(written), "  app:\n")
		return app
	}

	app := apply(`{"depends_on":{"db":{"condition":"service_healthy"}},"healthcheck":{"test":["CMD","true"],"interval":"5s"},"init":true}`)
	for _, want := range []string{"depends_on:\n      db:\n        condition: service_healthy", "healthcheck:\n      test:", "interval: 5s", "init: true"} {
		if !strings.Contains(app, want) {
			t.Fatalf("missing %q in:\n%s", want, app)
		}
	}

	app = apply(`{"depends_on":{},"healthcheck":{},"init":false}`)
	for _, gone := range []string{"depends_on", "healthcheck", "init"} {
		if strings.Contains(app, gone) {
			t.Fatalf("%s not removed:\n%s", gone, app)
		}
	}
	if !strings.Contains(app, "image: nginx") {
		t.Fatalf("service lost its image:\n%s", app)
	}
}
