package vulnscan

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

func startScanStatus(t *testing.T, scannerHealth int, stackName string) (int, string) {
	return startScanWithQuery(t, scannerHealth, stackName, "")
}

func startScanWithQuery(t *testing.T, scannerHealth int, stackName, query string) (int, string) {
	t.Helper()
	scanner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(scannerHealth)
		w.Write([]byte(`{"available":true}`))
	}))
	t.Cleanup(scanner.Close)
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	service, err := NewService(ServiceConfig{StackLocation: t.TempDir(), PersistenceDir: t.TempDir(), GrypeScannerURL: scanner.URL}, logger)
	if err != nil {
		t.Fatal(err)
	}
	e := echo.New()
	request := httptest.NewRequest(http.MethodPost, "/"+query, nil)
	recorder := httptest.NewRecorder()
	c := e.NewContext(request, recorder)
	c.SetParamNames("stackName")
	c.SetParamValues(stackName)
	if err := NewHandler(service).StartScan(c); err != nil {
		t.Fatal(err)
	}
	return recorder.Code, recorder.Body.String()
}

func TestStartScanReportsAnUnavailableScannerAsServiceUnavailable(t *testing.T) {
	status, body := startScanStatus(t, http.StatusServiceUnavailable, "web")
	if status != http.StatusServiceUnavailable || !strings.Contains(body, "grype-scanner unreachable") {
		t.Fatalf("status=%d body=%s", status, body)
	}
}

func TestStartScanStillRejectsAMissingStackAsABadRequest(t *testing.T) {
	status, body := startScanStatus(t, http.StatusOK, "missing")
	if status != http.StatusBadRequest || !strings.Contains(body, "stack 'missing' not found") {
		t.Fatalf("status=%d body=%s", status, body)
	}
}
