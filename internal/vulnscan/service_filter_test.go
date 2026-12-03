package vulnscan

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

func TestStartScanRefusesServiceNamesThatAreNotNames(t *testing.T) {
	for _, services := range []string{"--format=table", "-q", "web,", "web,--status=exited", "web db"} {
		status, body := startScanWithQuery(t, http.StatusOK, "web", "?services="+url.QueryEscape(services))
		if status != http.StatusBadRequest || !strings.Contains(body, "Invalid service name") {
			t.Errorf("services %q: status=%d body=%s", services, status, body)
		}
	}
}

type allowAll struct{}

func (allowAll) CheckCompose(context.Context, string, string, docker.ComposeFiles, bool) error {
	return nil
}

func TestScanServiceNamesAreNeverReadAsComposeFlags(t *testing.T) {
	binDir := t.TempDir()
	recorded := filepath.Join(binDir, "args")
	fakeDocker := "#!/bin/sh\necho \"$@\" > " + recorded + "\necho '[]'\n"
	if err := os.WriteFile(filepath.Join(binDir, "docker"), []byte(fakeDocker), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":/usr/bin:/bin")
	stacks := t.TempDir()
	if err := os.MkdirAll(filepath.Join(stacks, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stacks, "app", "compose.yaml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{commandExec: docker.NewCommandExecutor(stacks, allowAll{}), logger: logger}

	if _, err := service.getStackServiceImages("app", []string{"web", "db"}); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(recorded)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(strings.TrimSpace(string(args)), "ps -a --no-trunc --format json -- web db") {
		t.Fatalf("docker was called with %s", args)
	}
}
