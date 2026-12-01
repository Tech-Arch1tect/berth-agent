package composeeditor

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

func composeHandlerForTest(t *testing.T) (*Handler, string) {
	t.Helper()
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	stacks := t.TempDir()
	return NewHandler(NewService(&config.Config{StackLocation: stacks}, logger)), stacks
}

func callCompose(t *testing.T, handler echo.HandlerFunc, method, stack, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, "/stacks/"+stack+"/compose", strings.NewReader(body))
	request.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	recorder := httptest.NewRecorder()
	c := echo.New().NewContext(request, recorder)
	c.SetParamNames("name")
	c.SetParamValues(stack)
	if err := handler(c); err != nil {
		t.Fatal(err)
	}
	return recorder
}

func TestComposeRoutesAnswerNotFoundForAMissingStack(t *testing.T) {
	handler, _ := composeHandlerForTest(t)
	for _, test := range []struct {
		name    string
		handler echo.HandlerFunc
		method  string
		body    string
	}{
		{"get", handler.GetComposeConfig, http.MethodGet, ""},
		{"preview", handler.UpdateCompose, http.MethodPatch, `{"changes":{},"preview":true}`},
		{"update", handler.UpdateCompose, http.MethodPatch, `{"changes":{}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := callCompose(t, test.handler, test.method, "missing", test.body)
			if recorder.Code != http.StatusNotFound || !strings.Contains(recorder.Body.String(), "stack not found") {
				t.Fatalf("status %d body %s", recorder.Code, recorder.Body.String())
			}
		})
	}
}

func TestComposeRoutesStillAnswerServerErrorsForOtherFailures(t *testing.T) {
	handler, stacks := composeHandlerForTest(t)
	stack := filepath.Join(stacks, "unreadable")
	if err := os.Mkdir(stack, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stack, "compose.yaml"), []byte("services: {}\n"), 0o000); err != nil {
		t.Fatal(err)
	}
	recorder := callCompose(t, handler.GetComposeConfig, http.MethodGet, "unreadable", "")
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("unreadable compose file: status %d body %s", recorder.Code, recorder.Body.String())
	}
}

func TestComposeReadExplainsStacksWithoutOneUsableComposeFile(t *testing.T) {
	handler, stacks := composeHandlerForTest(t)
	if err := os.Mkdir(filepath.Join(stacks, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	twoFiles := filepath.Join(stacks, "two-files")
	if err := os.Mkdir(twoFiles, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"compose.yaml", "docker-compose.yml"} {
		if err := os.WriteFile(filepath.Join(twoFiles, name), []byte("services: {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if recorder := callCompose(t, handler.GetComposeConfig, http.MethodGet, "empty", ""); recorder.Code != http.StatusNotFound {
		t.Fatalf("stack without a compose file: status %d body %s", recorder.Code, recorder.Body.String())
	}
	recorder := callCompose(t, handler.GetComposeConfig, http.MethodGet, "two-files", "")
	if recorder.Code != http.StatusUnprocessableEntity || !strings.Contains(recorder.Body.String(), "compose.yaml, docker-compose.yml") {
		t.Fatalf("stack with two compose files: status %d body %s", recorder.Code, recorder.Body.String())
	}
}

func TestRejectedComposeChangesAnswerUnprocessableWithoutHostPaths(t *testing.T) {
	handler, stacks := composeHandlerForTest(t)
	stack := filepath.Join(stacks, "demo")
	if err := os.Mkdir(stack, 0o755); err != nil {
		t.Fatal(err)
	}
	original := "services:\n  app:\n    image: busybox\n    command:\n      run: now\n"
	if err := os.WriteFile(filepath.Join(stack, "compose.yml"), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name   string
		body   string
		reason string
	}{
		{"invalid result on update", `{"changes":{}}`, "validating compose.yml: services.app.command must be"},
		{"invalid result on preview", `{"changes":{},"preview":true}`, "validating compose.yml: services.app.command must be"},
		{"unknown service", `{"changes":{"service_changes":{"nope":{"image":"busybox"}}}}`, "service not found: nope"},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := callCompose(t, handler.UpdateCompose, http.MethodPatch, "demo", test.body)
			body := recorder.Body.String()
			if recorder.Code != http.StatusUnprocessableEntity || !strings.Contains(body, test.reason) {
				t.Fatalf("status %d body %s", recorder.Code, body)
			}
			if strings.Contains(body, stacks) || strings.Contains(body, "compose-validate") {
				t.Fatalf("reason exposes a host path: %s", body)
			}
		})
	}

	written, err := os.ReadFile(filepath.Join(stack, "compose.yml"))
	if err != nil || string(written) != original {
		t.Fatalf("a rejected change rewrote the compose file: %q %v", written, err)
	}
}
