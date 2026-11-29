package backup

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
)

const resticSnapshotLine = `{"time":"2026-11-29T23:22:14Z","tree":"00ae","paths":["/src"],"hostname":"h","message_type":"snapshot","struct_type":"snapshot"}`

func resticNode(kind, nodePath string) string {
	name := nodePath[strings.LastIndex(nodePath, "/")+1:]
	return `{"name":"` + name + `","type":"` + kind + `","path":"` + nodePath + `","size":3,"message_type":"node","struct_type":"node"}`
}

func resticOutput(lines ...string) string {
	return strings.Join(append([]string{resticSnapshotLine}, lines...), "\n") + "\n"
}

func TestDirectoryListingTellsMissingPathsFromEmptyDirectories(t *testing.T) {
	for _, test := range []struct {
		name, output, path string
		names              string
		err                error
	}{
		{"directory", resticOutput(resticNode("dir", "/src/data"), resticNode("file", "/src/data/a.txt"), resticNode("dir", "/src/data/sub")), "/src/data", "sub,a.txt", nil},
		{"component root", resticOutput(resticNode("dir", "/src"), resticNode("dir", "/src/data")), "/src", "data", nil},
		{"empty directory", resticOutput(resticNode("dir", "/src/empty")), "/src/empty", "", nil},
		{"missing path", resticOutput(), "/src/missing", "", ErrPathNotFound},
		{"file", resticOutput(resticNode("file", "/src/data/a.txt")), "/src/data/a.txt", "", ErrNotADirectory},
	} {
		t.Run(test.name, func(t *testing.T) {
			entries, err := directoryListing(test.output, test.path)
			if !errors.Is(err, test.err) {
				t.Fatalf("err = %v, want %v", err, test.err)
			}
			names := []string{}
			for _, entry := range entries {
				names = append(names, entry.Name)
			}
			if strings.Join(names, ",") != test.names {
				t.Fatalf("entries = %v, want %s", names, test.names)
			}
			if err == nil && entries == nil {
				t.Fatal("a directory listing must be an empty list, not nil")
			}
		})
	}
}

func TestBrowseErrorsAnswerNotFoundAndBadRequest(t *testing.T) {
	for _, test := range []struct {
		err    error
		status int
	}{
		{ErrPathNotFound, http.StatusNotFound},
		{ErrNotADirectory, http.StatusBadRequest},
	} {
		recorder := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), recorder)
		if err := (&Handler{}).sendBrowseError(c, test.err); err != nil {
			t.Fatal(err)
		}
		if recorder.Code != test.status || !strings.Contains(recorder.Body.String(), test.err.Error()) {
			t.Fatalf("%v: status=%d body=%s", test.err, recorder.Code, recorder.Body.String())
		}
	}
}
