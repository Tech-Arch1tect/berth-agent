package files

import (
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/tech-arch1tect/berth-agent/internal/audit"
)

func TestDownloadNameCannotAddDispositionParameters(t *testing.T) {
	f := newContainmentFixture(t)
	auditService, err := audit.NewService(false, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(f.service, auditService)

	for _, name := range []string{`a"; filename*=UTF-8''evil.html`, "résumé.txt", "plain.txt"} {
		recorder := httptest.NewRecorder()
		query := url.Values{"path": {"src.txt"}, "filename": {name}}
		c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/download?"+query.Encode(), nil), recorder)
		c.SetParamNames("stackName")
		c.SetParamValues("web")
		if err := handler.DownloadFile(c); err != nil {
			t.Fatal(err)
		}
		if recorder.Code != http.StatusOK {
			t.Fatalf("%q: status %d", name, recorder.Code)
		}

		disposition, params, err := mime.ParseMediaType(recorder.Header().Get("Content-Disposition"))
		if err != nil {
			t.Fatalf("%q: header %q does not parse: %v", name, recorder.Header().Get("Content-Disposition"), err)
		}
		if disposition != "attachment" || len(params) != 1 || params["filename"] != name {
			t.Fatalf("%q: header %q gave %s %v", name, recorder.Header().Get("Content-Disposition"), disposition, params)
		}
	}
}
