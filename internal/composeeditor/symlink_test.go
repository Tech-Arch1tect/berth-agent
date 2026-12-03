package composeeditor

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const composeChange = `{"changes":{"service_changes":{"app":{"image":"busybox:2"}}}}`

func composeStacks(t *testing.T) (*Handler, string, string) {
	t.Helper()
	handler, stacks := composeHandlerForTest(t)
	web := filepath.Join(stacks, "web")
	other := filepath.Join(stacks, "other")
	for _, dir := range []string{web, other} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return handler, web, other
}

func TestComposeWriteNeverFollowsASymlinkOutOfTheStack(t *testing.T) {
	const original = "services:\n  app:\n    image: busybox\n"
	handler, web, other := composeStacks(t)
	victim := filepath.Join(other, "docker-compose.yml")
	if err := os.WriteFile(victim, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(web, "docker-compose.yml")); err != nil {
		t.Fatal(err)
	}

	recorder := callCompose(t, handler.UpdateCompose, http.MethodPatch, "web", composeChange)
	if recorder.Code == http.StatusOK {
		t.Fatalf("write through the symlink succeeded: %s", recorder.Body.String())
	}
	if content, err := os.ReadFile(victim); err != nil || string(content) != original {
		t.Fatalf("victim changed: %q %v", content, err)
	}
	if recorder := callCompose(t, handler.GetComposeConfig, http.MethodGet, "web", ""); recorder.Code == http.StatusOK || strings.Contains(recorder.Body.String(), "busybox") {
		t.Fatalf("read through the symlink succeeded: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestComposeWriteFollowsASymlinkInsideTheStack(t *testing.T) {
	handler, web, _ := composeStacks(t)
	real := filepath.Join(web, "real.yml")
	if err := os.WriteFile(real, []byte("services:\n  app:\n    image: busybox\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.yml", filepath.Join(web, "docker-compose.yml")); err != nil {
		t.Fatal(err)
	}

	if recorder := callCompose(t, handler.UpdateCompose, http.MethodPatch, "web", composeChange); recorder.Code != http.StatusOK {
		t.Fatalf("status %d body %s", recorder.Code, recorder.Body.String())
	}
	if content, err := os.ReadFile(real); err != nil || !strings.Contains(string(content), "busybox:2") {
		t.Fatalf("target not updated: %q %v", content, err)
	}
}
