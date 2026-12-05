package stack

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/composepolicy"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

type noGrants struct{}

func (noGrants) DiscardGrants(string) (bool, error) { return false, nil }

func TestANewStackDoesNotInheritARemovedStacksGrants(t *testing.T) {
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	stacks, secrets, backups, persistence, grants := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	policy, err := composepolicy.New(&config.Config{
		StackLocation:     stacks,
		SecretsLocation:   secrets,
		BackupLocation:    backups,
		ComposeGrantsDir:  grants,
		ComposeGrantTypes: "docker_socket",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := policy.SetGrants("app", composepolicy.Grants{DockerSocket: true}); err != nil {
		t.Fatal(err)
	}

	service := &Service{
		stackLocation:        stacks,
		secretsLocation:      secrets,
		backupPersistenceDir: persistence,
		commandExec:          docker.NewCommandExecutor(stacks, policy),
		grants:               policy,
		logger:               logger,
	}
	if _, err := service.CreateStack("app"); err != nil {
		t.Fatal(err)
	}

	compose := filepath.Join(stacks, "app", "docker-compose.yml")
	if err := os.WriteFile(compose, []byte("services:\n  web:\n    image: busybox\n    volumes: [/var/run/docker.sock:/var/run/docker.sock]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := docker.FindComposeFiles(filepath.Join(stacks, "app"))
	if err != nil {
		t.Fatal(err)
	}
	if err := policy.CheckCompose(t.Context(), "app", "app", files, false); !errors.Is(err, docker.ErrComposePolicy) {
		t.Fatalf("the new stack used the removed stack's docker socket grant: %v", err)
	}
}
