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

func TestComposeValidationNeverReadsFilesOutsideTheStack(t *testing.T) {
	handler, stacks := composeHandlerForTest(t)
	stack := filepath.Join(stacks, "demo")
	other := filepath.Join(stacks, "other")
	for _, dir := range []string{stack, other} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(other, "compose.yml"), []byte("services:\n  db:\n    image: busybox\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stack, "extra.yml"), []byte("services:\n  extra:\n    image: busybox\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	preview := `{"changes":{"service_changes":{"app":{"image":"busybox:2"}}},"preview":true}`
	withInclude := func(target string) string {
		return "include:\n  - " + target + "\nservices:\n  app:\n    image: busybox\n"
	}

	refusals := map[string]string{}
	for _, target := range []string{"../other/compose.yml", "../missing.yml", filepath.Join(other, "compose.yml"), "/nonexistent/compose.yml", "https://example.com/compose.yml"} {
		if err := os.WriteFile(filepath.Join(stack, "compose.yml"), []byte(withInclude(target)), 0o644); err != nil {
			t.Fatal(err)
		}
		recorder := callCompose(t, handler.UpdateCompose, http.MethodPatch, "demo", preview)
		body := strings.ReplaceAll(recorder.Body.String(), target, "<target>")
		if recorder.Code != http.StatusUnprocessableEntity || strings.Contains(body, stacks) {
			t.Fatalf("include %s: status %d body %s", target, recorder.Code, recorder.Body.String())
		}
		refusals[target] = body
	}
	if refusals["../other/compose.yml"] != refusals["../missing.yml"] || refusals[filepath.Join(other, "compose.yml")] != refusals["/nonexistent/compose.yml"] {
		t.Fatalf("refusals tell existing and missing files apart: %v", refusals)
	}

	if err := os.WriteFile(filepath.Join(stack, "compose.yml"), []byte(withInclude("extra.yml")), 0o644); err != nil {
		t.Fatal(err)
	}
	if recorder := callCompose(t, handler.UpdateCompose, http.MethodPatch, "demo", preview); recorder.Code != http.StatusOK {
		t.Fatalf("include inside the stack: status %d body %s", recorder.Code, recorder.Body.String())
	}
	entries, err := os.ReadDir(stack)
	if err != nil || len(entries) != 2 {
		t.Fatalf("validation left files in the stack: %v %v", entries, err)
	}

	if err := os.WriteFile(filepath.Join(other, ".env"), []byte("TOKEN=x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"env_file", "label_file"} {
		answers := map[string]string{}
		for _, target := range []string{"../other/.env", "../other/missing.env"} {
			content := "services:\n  app:\n    image: busybox\n    " + key + ": [" + target + "]\n"
			if err := os.WriteFile(filepath.Join(stack, "compose.yml"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			recorder := callCompose(t, handler.UpdateCompose, http.MethodPatch, "demo", preview)
			answers[target] = strings.ReplaceAll(recorder.Body.String(), target, "<target>")
			if recorder.Code != http.StatusOK {
				t.Fatalf("%s %s: status %d body %s", key, target, recorder.Code, recorder.Body.String())
			}
		}
		if answers["../other/.env"] != answers["../other/missing.env"] {
			t.Fatalf("%s answers tell existing and missing files apart: %v", key, answers)
		}
	}
}
