package stack

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

func TestCreateStackRefusesNameSharingAProject(t *testing.T) {
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	stackLocation := t.TempDir()
	if err := os.Mkdir(filepath.Join(stackLocation, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	service := &Service{
		stackLocation: stackLocation,
		commandExec:   docker.NewCommandExecutor(stackLocation, nil),
		grants:        noGrants{},
		logger:        logger,
	}

	if _, err := service.CreateStack("We.b"); !errors.Is(err, docker.ErrProjectNameCollision) {
		t.Fatalf("expected a project name collision, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(stackLocation, "We.b")); !os.IsNotExist(err) {
		t.Fatalf("refused stack directory was created: %v", err)
	}
	if _, err := service.CreateStack("api"); err != nil {
		t.Fatalf("expected api to be created, got %v", err)
	}
}
