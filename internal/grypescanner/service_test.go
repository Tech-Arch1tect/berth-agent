package grypescanner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

func TestScanImageNamesTheSourcesAndKeepsGrypesReason(t *testing.T) {
	dir := t.TempDir()
	recorded := filepath.Join(dir, "args")
	fake := filepath.Join(dir, "grype")
	script := "#!/bin/sh\nfor arg in \"$@\"; do echo \"$arg\"; done > " + recorded + "\necho \"failed to catalog: could not resolve image\" >&2\nexit 1\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{grypePath: fake, available: true, timeout: time.Minute, logger: logger}

	response, err := service.ScanImage(context.Background(), "registry:2")
	if err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(recorded)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(args)); strings.Join(got, " ") != "--from docker --from registry -o json -- registry:2" {
		t.Fatalf("grype arguments %q", got)
	}
	if response.Status != StatusFailed || response.Error != "failed to catalog: could not resolve image" {
		t.Fatalf("status=%s error=%q", response.Status, response.Error)
	}
}
