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
	if err := os.Mkdir(filepath.Join(stacks, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	recorder := callCompose(t, handler.GetComposeConfig, http.MethodGet, "empty", "")
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("stack without a compose file: status %d body %s", recorder.Code, recorder.Body.String())
	}
}
