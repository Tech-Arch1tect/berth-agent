package stack

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/tech-arch1tect/berth-agent/internal/audit"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

func stackHandlerForTest(t *testing.T) (*Handler, string) {
	t.Helper()
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	stackLocation := t.TempDir()
	service := &Service{
		stackLocation: stackLocation,
		commandExec:   docker.NewCommandExecutor(stackLocation, nil),
		grants:        noGrants{},
		logger:        logger,
	}
	return NewHandler(service, &audit.Service{}), stackLocation
}

func callStackRead(t *testing.T, handler echo.HandlerFunc, stack string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/stacks/"+stack, nil), recorder)
	c.SetParamNames("name")
	c.SetParamValues(stack)
	if err := handler(c); err != nil {
		t.Fatal(err)
	}
	return recorder
}

func TestStackReadsDistinguishMissingStacksFromUnusableCompose(t *testing.T) {
	handler, stackLocation := stackHandlerForTest(t)
	twoFiles := filepath.Join(stackLocation, "two-files")
	if err := os.Mkdir(twoFiles, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"compose.yaml", "docker-compose.yml"} {
		if err := os.WriteFile(filepath.Join(twoFiles, name), []byte("services: {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	routes := map[string]echo.HandlerFunc{
		"details":     handler.GetStackDetails,
		"networks":    handler.GetStackNetworks,
		"volumes":     handler.GetStackVolumes,
		"environment": handler.GetStackEnvironmentVariables,
	}
	for name, route := range routes {
		t.Run(name, func(t *testing.T) {
			if recorder := callStackRead(t, route, "missing"); recorder.Code != http.StatusNotFound {
				t.Fatalf("missing stack: status %d body %s", recorder.Code, recorder.Body.String())
			}
			recorder := callStackRead(t, route, "two-files")
			if recorder.Code != http.StatusUnprocessableEntity || !strings.Contains(recorder.Body.String(), "compose.yaml, docker-compose.yml") {
				t.Fatalf("stack with two compose files: status %d body %s", recorder.Code, recorder.Body.String())
			}
		})
	}
	if recorder := callStackRead(t, handler.GetContainerImageDetails, "missing"); recorder.Code != http.StatusNotFound {
		t.Fatalf("image details of a missing stack: status %d body %s", recorder.Code, recorder.Body.String())
	}
}

func TestStackDetailsOfAStackWithoutComposeFileIsNotFound(t *testing.T) {
	handler, stackLocation := stackHandlerForTest(t)
	if err := os.Mkdir(filepath.Join(stackLocation, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if recorder := callStackRead(t, handler.GetStackDetails, "empty"); recorder.Code != http.StatusNotFound {
		t.Fatalf("status %d body %s", recorder.Code, recorder.Body.String())
	}
}
