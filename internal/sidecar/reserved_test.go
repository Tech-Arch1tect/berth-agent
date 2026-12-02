package sidecar

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
)

func TestAgentStackRoutesAreRefusedWhateverTheParameterName(t *testing.T) {
	for _, test := range []struct {
		param  string
		stack  string
		status int
	}{
		{"stackName", AgentStackName, http.StatusForbidden},
		{"name", AgentStackName, http.StatusForbidden},
		{"stackName", "app", http.StatusNoContent},
		{"name", "berth-agent-tools", http.StatusNoContent},
	} {
		recorder := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/", nil), recorder)
		c.SetParamNames(test.param)
		c.SetParamValues(test.stack)
		handler := RefuseAgentStack(func(c echo.Context) error { return c.NoContent(http.StatusNoContent) })
		if err := handler(c); err != nil {
			t.Fatal(err)
		}
		if recorder.Code != test.status {
			t.Fatalf("%s=%s: status %d, want %d", test.param, test.stack, recorder.Code, test.status)
		}
	}
}
