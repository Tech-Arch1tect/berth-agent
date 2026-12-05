package stack

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

func TestCreateStackRefusesANameWithDataLeftByARemovedStack(t *testing.T) {
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	stackLocation, secrets, persistence := t.TempDir(), t.TempDir(), t.TempDir()
	service := &Service{
		stackLocation:        stackLocation,
		secretsLocation:      secrets,
		backupPersistenceDir: persistence,
		commandExec:          docker.NewCommandExecutor(stackLocation, nil),
		grants:               noGrants{},
		logger:               logger,
	}

	for name, leftover := range map[string]string{
		"old-secrets": filepath.Join(secrets, "old-secrets"),
		"old-runs":    filepath.Join(persistence, "old-runs"),
		"old-index":   filepath.Join(persistence, "old-index.index.json"),
	} {
		if err := os.MkdirAll(leftover, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := service.CreateStack(name); !errors.Is(err, ErrLeftoverStackData) {
			t.Errorf("%s: expected a refusal for leftover data, got %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(stackLocation, name)); !os.IsNotExist(err) {
			t.Errorf("%s: refused stack directory was created: %v", name, err)
		}
		if err := os.RemoveAll(leftover); err != nil {
			t.Fatal(err)
		}
		if _, err := service.CreateStack(name); err != nil {
			t.Errorf("%s: expected creation once the leftovers are gone, got %v", name, err)
		}
	}
}
