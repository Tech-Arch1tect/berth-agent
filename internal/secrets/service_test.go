package secrets

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/audit"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

type fixture struct {
	service *Service
	secrets string
	stacks  string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	stacks := filepath.Join(root, "stacks")
	secrets := filepath.Join(root, "var", "lib", "berth", "secrets")
	if err := os.MkdirAll(filepath.Join(stacks, "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	return fixture{
		service: NewService(&config.Config{StackLocation: stacks, SecretsLocation: secrets}, logger),
		secrets: secrets,
		stacks:  stacks,
	}
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestSetWritesTheValueWithLockedDirectories(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(f.secrets, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Set("demo", "db_password", []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Set("demo", "db_password", []byte("second")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.secrets, "demo", "db_password")
	content, err := os.ReadFile(path)
	if err != nil || string(content) != "second" {
		t.Fatalf("content %q %v", content, err)
	}
	if got := mode(t, path); got != 0o644 {
		t.Fatalf("file mode %o", got)
	}
	for _, dir := range []string{f.secrets, filepath.Join(f.secrets, "demo")} {
		if got := mode(t, dir); got != 0o700 {
			t.Fatalf("%s mode %o", dir, got)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(f.secrets, "demo"))
	if len(entries) != 1 {
		t.Fatalf("temporary files left behind: %v", entries)
	}

	listed, err := f.service.List("demo")
	if err != nil || len(listed) != 1 || listed[0].Name != "db_password" || listed[0].Path != path {
		t.Fatalf("list %v %v", listed, err)
	}
}

func TestGenerateWritesADifferentRandomValueEachTime(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.secrets, "demo", "token")
	var values []string
	settings, err := GenerateOptions{}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.service.Generate("demo", "token", settings); err != nil {
			t.Fatal(err)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		values = append(values, string(content))
	}
	if len(values[0]) != DefaultGeneratedLength || values[0] == values[1] {
		t.Fatalf("generated values %q", values)
	}
}

func TestRefusals(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(filepath.Join(f.secrets, "demo"), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.secrets, "demo", "linked")); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name  string
		err   error
		apply func() error
	}{
		{"unknown stack", ErrStackNotFound, func() error { return f.service.Set("missing", "a", []byte("x")) }},
		{"stack traversal", ErrStackNotFound, func() error { return f.service.Set("..", "a", []byte("x")) }},
		{"name traversal", ErrInvalidSecretName, func() error { return f.service.Set("demo", "../a", []byte("x")) }},
		{"hidden name", ErrInvalidSecretName, func() error { return f.service.Set("demo", ".a", []byte("x")) }},
		{"empty value", ErrValueEmpty, func() error { return f.service.Set("demo", "a", nil) }},
		{"large value", ErrValueTooLarge, func() error { return f.service.Set("demo", "a", bytes.Repeat([]byte("x"), MaxValueBytes+1)) }},
		{"symlink write", ErrUnsafePath, func() error { return f.service.Set("demo", "linked", []byte("x")) }},
		{"symlink delete", ErrUnsafePath, func() error { return f.service.Delete("demo", "linked") }},
		{"missing delete", ErrSecretNotFound, func() error { return f.service.Delete("demo", "absent") }},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := test.apply(); !errors.Is(err, test.err) {
				t.Fatalf("got %v, want %v", err, test.err)
			}
		})
	}
	if content, _ := os.ReadFile(outside); string(content) != "keep" {
		t.Fatalf("a symlinked target was overwritten: %q", content)
	}
}

func TestHandlerNeverReturnsTheValue(t *testing.T) {
	f := newFixture(t)
	auditService, err := audit.NewService(false, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(f.service, auditService)
	call := func(method string, fn echo.HandlerFunc, secret, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, "/", strings.NewReader(body))
		request.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		recorder := httptest.NewRecorder()
		c := echo.New().NewContext(request, recorder)
		c.SetParamNames("stackName", "secretName")
		c.SetParamValues("demo", secret)
		if err := fn(c); err != nil {
			t.Fatal(err)
		}
		return recorder
	}

	responses := []*httptest.ResponseRecorder{
		call(http.MethodPut, handler.Set, "db_password", `{"value":"hunter2-value"}`),
		call(http.MethodPost, handler.Generate, "token", ""),
		call(http.MethodGet, handler.List, "", ""),
	}
	generated, _ := os.ReadFile(filepath.Join(f.secrets, "demo", "token"))
	for _, response := range responses {
		body := response.Body.String()
		if response.Code >= 300 || strings.Contains(body, "hunter2-value") || strings.Contains(body, string(generated)) {
			t.Fatalf("status %d body %s", response.Code, body)
		}
	}
	if body := responses[2].Body.String(); !strings.Contains(body, `"db_password"`) || !strings.Contains(body, `"token"`) {
		t.Fatalf("list %s", body)
	}
	if response := call(http.MethodDelete, handler.Delete, "db_password", ""); response.Code != http.StatusNoContent {
		t.Fatalf("delete status %d", response.Code)
	}
}
