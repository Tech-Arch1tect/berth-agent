package operations

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tech-arch1tect/berth-agent/internal/logging"
	"github.com/tech-arch1tect/berth-agent/internal/sidecar"
)

func TestBackupOperationsOnTheAgentStackAreRefused(t *testing.T) {
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	stacks := t.TempDir()
	if err := os.Mkdir(filepath.Join(stacks, sidecar.AgentStackName), 0o755); err != nil {
		t.Fatal(err)
	}
	service := NewService(stacks, "token", nil, logger, nil, nil, 20, 1<<20)

	for _, command := range []string{"create-backup", "restore-backup"} {
		_, err := service.StartOperation(context.Background(), sidecar.AgentStackName, OperationRequest{Command: command, Services: []string{"berth-agent"}})
		if !errors.Is(err, sidecar.ErrAgentStackReserved) {
			t.Fatalf("%s on the agent stack: %v", command, err)
		}
	}
	if len(service.activeOperations) != 0 {
		t.Fatalf("a refused operation was registered: %v", service.activeOperations)
	}
}
