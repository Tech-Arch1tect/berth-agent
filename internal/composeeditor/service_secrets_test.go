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

func TestServiceSecretsAreAttachedAndRemoved(t *testing.T) {
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	stacks := t.TempDir()
	stack := filepath.Join(stacks, "demo")
	if err := os.Mkdir(stack, 0o755); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(t.TempDir(), "db_password")
	if err := os.WriteFile(secretFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	composeFile := filepath.Join(stack, "compose.yml")
	original := "services:\n  db:\n    image: postgres\nsecrets:\n  db_password:\n    file: " + secretFile + "\n"
	if err := os.WriteFile(composeFile, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	service := NewService(&config.Config{StackLocation: stacks}, logger)

	apply := func(body string) string {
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
			ServiceChanges: map[string]types.ServiceChanges{"db": atAgent},
		}); err != nil {
			t.Fatal(err)
		}
		written, err := os.ReadFile(composeFile)
		if err != nil {
			t.Fatal(err)
		}
		db, _, _ := strings.Cut(string(written), "\nsecrets:")
		return db
	}

	if db := apply(`{"secrets":["db_password"]}`); !strings.Contains(db, "secrets:\n      - db_password") {
		t.Fatalf("secret not attached:\n%s", db)
	}
	if db := apply(`{"secrets":[]}`); strings.Contains(db, "secrets") {
		t.Fatalf("secret not removed:\n%s", db)
	}
}
