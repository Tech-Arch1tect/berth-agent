package logs

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

func TestStackLogsDistinguishMissingStacksFromUnusableCompose(t *testing.T) {
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	stackLocation := t.TempDir()
	twoFiles := filepath.Join(stackLocation, "two-files")
	if err := os.Mkdir(twoFiles, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"compose.yaml", "docker-compose.yml"} {
		if err := os.WriteFile(filepath.Join(twoFiles, name), []byte("services: {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	handler := NewHandler(NewService(docker.NewCommandExecutor(stackLocation, nil), logger))

	call := func(stack string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/stacks/"+stack+"/logs", nil), recorder)
		c.SetParamNames("stackName")
		c.SetParamValues(stack)
		if err := handler.GetStackLogs(c); err != nil {
			t.Fatal(err)
		}
		return recorder
	}

	if recorder := call("missing"); recorder.Code != http.StatusNotFound {
		t.Fatalf("missing stack: status %d body %s", recorder.Code, recorder.Body.String())
	}
	recorder := call("two-files")
	if recorder.Code != http.StatusUnprocessableEntity || !strings.Contains(recorder.Body.String(), "compose.yaml, docker-compose.yml") {
		t.Fatalf("stack with two compose files: status %d body %s", recorder.Code, recorder.Body.String())
	}
}
