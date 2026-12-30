package files

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/tech-arch1tect/berth-agent/internal/audit"
)

func sendUpload(t *testing.T, service *Service, fields map[string]string) (int, string) {
	t.Helper()
	auditService, err := audit.NewService(false, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for name, value := range fields {
		if err := form.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	part, err := form.CreateFormFile("file", "local.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("new")); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/", &body)
	request.Header.Set(echo.HeaderContentType, form.FormDataContentType())
	recorder := httptest.NewRecorder()
	c := echo.New().NewContext(request, recorder)
	c.SetParamNames("stackName")
	c.SetParamValues("web")
	if err := NewHandler(service, auditService).UploadFile(c); err != nil {
		t.Fatal(err)
	}
	return recorder.Code, recorder.Body.String()
}

func TestUploadAppliesTheRequestedAttributes(t *testing.T) {
	service, stack := rootGuardService(t)
	status, body := sendUpload(t, service, map[string]string{
		"path":        "sub/new.txt",
		"mode":        "640",
		"owner_id":    strconv.Itoa(os.Getuid()),
		"group_id":    strconv.Itoa(os.Getgid()),
		"create_only": "true",
	})
	if status != http.StatusOK {
		t.Fatalf("got %d %s", status, body)
	}
	requireFile(t, filepath.Join(stack, "sub", "new.txt"), "new", 0o640)
}

func TestUploadRefusals(t *testing.T) {
	for _, test := range []struct {
		name   string
		fields map[string]string
		reason string
	}{
		{"name in use", map[string]string{"create_only": "true"}, "already exists"},
		{"unknown create_only value", map[string]string{"create_only": "maybe"}, "create_only"},
		{"owner that is not a number", map[string]string{"owner_id": "root"}, "owner_id"},
		{"negative group", map[string]string{"group_id": "-1"}, "group_id"},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, stack := rootGuardService(t)
			target := filepath.Join(stack, "target")
			writeWithMode(t, target, "old", 0o600)
			test.fields["path"] = "target"
			status, body := sendUpload(t, service, test.fields)
			if status != http.StatusBadRequest || !strings.Contains(body, test.reason) {
				t.Errorf("got %d %s", status, body)
			}
			requireFile(t, target, "old", 0o600)
			requireNoTemporaryFiles(t, stack)
		})
	}
}

func TestUploadReplacesByDefault(t *testing.T) {
	service, stack := rootGuardService(t)
	target := filepath.Join(stack, "target")
	for _, createOnly := range []string{"", "false"} {
		writeWithMode(t, target, "old", 0o600)
		if status, body := sendUpload(t, service, map[string]string{"path": "target", "create_only": createOnly}); status != http.StatusOK {
			t.Fatalf("got %d %s", status, body)
		}
		requireFile(t, target, "new", 0o600)
	}
}
