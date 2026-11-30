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

func TestRemovingAServicesLastNetworkSurvivesForwardingAndDropsTheKey(t *testing.T) {
	var received types.ServiceChanges
	if err := json.Unmarshal([]byte(`{"networks":{}}`), &received); err != nil {
		t.Fatal(err)
	}
	forwarded, err := json.Marshal(received)
	if err != nil {
		t.Fatal(err)
	}
	var atAgent types.ServiceChanges
	if err := json.Unmarshal(forwarded, &atAgent); err != nil {
		t.Fatal(err)
	}
	if atAgent.Networks == nil {
		t.Fatalf("an explicit empty networks map was lost when re-sent: %s", forwarded)
	}
	omitted, _ := json.Marshal(types.ServiceChanges{})
	if strings.Contains(string(omitted), "networks") {
		t.Fatalf("an omitted networks field is sent: %s", omitted)
	}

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
	original := "services:\n  app:\n    image: busybox\n    networks:\n      back: {}\n  db:\n    image: busybox\n    networks:\n      back: {}\nnetworks:\n  back: {}\n"
	if err := os.WriteFile(composeFile, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	service := NewService(&config.Config{StackLocation: stacks}, logger)
	if err := service.UpdateCompose(context.Background(), "demo", ComposeChanges{
		ServiceChanges: map[string]types.ServiceChanges{"app": atAgent},
	}); err != nil {
		t.Fatal(err)
	}

	written, err := os.ReadFile(composeFile)
	if err != nil {
		t.Fatal(err)
	}
	app, db, _ := strings.Cut(string(written), "  db:")
	if strings.Contains(app, "networks") {
		t.Fatalf("app still declares networks:\n%s", written)
	}
	if !strings.Contains(db, "back: {}") {
		t.Fatalf("db lost its network:\n%s", written)
	}
}
