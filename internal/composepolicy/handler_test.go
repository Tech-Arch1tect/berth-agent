package composepolicy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/audit"
)

func callGrants(t *testing.T, handler echo.HandlerFunc, method, stack, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, "/stacks/"+stack+"/compose-grants", strings.NewReader(body))
	request.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	recorder := httptest.NewRecorder()
	c := echo.New().NewContext(request, recorder)
	c.SetParamNames("stackName")
	c.SetParamValues(stack)
	if err := handler(c); err != nil {
		t.Fatal(err)
	}
	return recorder
}

func TestGrantsRoutesReportViolationsAndStoreValidGrants(t *testing.T) {
	f := newFixture(t, "networks,capabilities")
	f.writeStack(t, "app", map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n    cap_add: [NET_ADMIN]\n"})
	handler := NewHandler(&config.Config{StackLocation: f.stacks}, f.policy, &audit.Service{})

	readStatus := func(recorder *httptest.ResponseRecorder) Status {
		t.Helper()
		var status Status
		if err := json.Unmarshal(recorder.Body.Bytes(), &status); err != nil {
			t.Fatalf("%v: %s", err, recorder.Body.String())
		}
		if status.Grants.Networks == nil || status.Grants.HostPaths == nil {
			t.Fatalf("grant lists must be empty lists, not null: %s", recorder.Body.String())
		}
		return status
	}

	recorder := callGrants(t, handler.Get, http.MethodGet, "app", "")
	status := readStatus(recorder)
	if recorder.Code != http.StatusOK || len(status.Violations) != 1 || status.Violations[0].Grant != KindCapabilities {
		t.Fatalf("status %d body %s", recorder.Code, recorder.Body.String())
	}
	if strings.Join(status.Ceiling, ",") != "networks,capabilities" {
		t.Fatalf("ceiling %v", status.Ceiling)
	}

	if recorder := callGrants(t, handler.Put, http.MethodPut, "app", `{"privileged": true}`); recorder.Code != http.StatusBadRequest {
		t.Fatalf("grant outside the ceiling: status %d body %s", recorder.Code, recorder.Body.String())
	}
	if recorder := callGrants(t, handler.Put, http.MethodPut, "app", `{"capabilities": ["NET_ADMIN"], "everything": true}`); recorder.Code != http.StatusBadRequest {
		t.Fatalf("unknown field: status %d body %s", recorder.Code, recorder.Body.String())
	}

	recorder = callGrants(t, handler.Put, http.MethodPut, "app", `{"capabilities": ["NET_ADMIN"]}`)
	if status := readStatus(recorder); recorder.Code != http.StatusOK || len(status.Violations) != 0 || len(status.Grants.Capabilities) != 1 {
		t.Fatalf("valid grant: status %d body %s", recorder.Code, recorder.Body.String())
	}

	for _, method := range []string{http.MethodGet, http.MethodPut} {
		route := handler.Get
		if method == http.MethodPut {
			route = handler.Put
		}
		if recorder := callGrants(t, route, method, "missing", `{}`); recorder.Code != http.StatusNotFound {
			t.Fatalf("%s missing stack: status %d", method, recorder.Code)
		}
		if recorder := callGrants(t, route, method, "..", `{}`); recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s invalid stack name: status %d", method, recorder.Code)
		}
	}
}
