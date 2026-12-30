package files

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tech-arch1tect/berth-agent/internal/stackfile"
)

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("connection lost") }

func writeWithMode(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func requireFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != content {
		t.Fatalf("content %q %v, want %q", got, err, content)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode() != mode {
		t.Fatalf("mode %v %v, want %v", info.Mode(), err, mode)
	}
}

func requireNoTemporaryFiles(t *testing.T, stack string) {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(stack, ".*.tmp"))
	if err != nil || len(left) != 0 {
		t.Fatalf("temporary files left behind: %v %v", left, err)
	}
}

func TestReplacingAFileKeepsItsPermissions(t *testing.T) {
	writers := map[string]func(s *Service, mode *string) error{
		"save": func(s *Service, mode *string) error {
			return s.WriteFile("web", WriteFileRequest{Path: "target", Content: "new", Mode: mode})
		},
		"upload": func(s *Service, mode *string) error {
			return s.WriteUploadedFile("web", UploadRequest{Path: "target", Mode: mode}, strings.NewReader("new"), 3)
		},
	}
	requested := "664"
	for name, write := range writers {
		for _, test := range []struct {
			name      string
			before    os.FileMode
			requested *string
			want      os.FileMode
		}{
			{"private", 0o600, nil, 0o600},
			{"executable", 0o755, nil, 0o755},
			{"group writable", 0o664, nil, 0o664},
			{"requested mode wins", 0o600, &requested, 0o664},
			{"setuid is dropped", 0o755 | os.ModeSetuid, nil, 0o755},
		} {
			t.Run(name+" "+test.name, func(t *testing.T) {
				service, stack := rootGuardService(t)
				target := filepath.Join(stack, "target")
				writeWithMode(t, target, "old", test.before)
				if err := write(service, test.requested); err != nil {
					t.Fatal(err)
				}
				requireFile(t, target, "new", test.want)
				requireNoTemporaryFiles(t, stack)
			})
		}
	}
}

func TestNewFileWithoutAModeIsReadable(t *testing.T) {
	service, stack := rootGuardService(t)
	if err := service.WriteFile("web", WriteFileRequest{Path: "sub/new.txt", Content: "new"}); err != nil {
		t.Fatal(err)
	}
	requireFile(t, filepath.Join(stack, "sub", "new.txt"), "new", 0o644)
}

func TestFailedReplacementKeepsTheOriginal(t *testing.T) {
	otherOwner := uint32(0)
	invalidMode := "999"
	for _, test := range []struct {
		name       string
		needsLimit bool
		write      func(s *Service) error
	}{
		{"save with an owner that cannot be set", true, func(s *Service) error {
			return s.WriteFile("web", WriteFileRequest{Path: "target", Content: "new", OwnerID: &otherOwner})
		}},
		{"upload with an owner that cannot be set", true, func(s *Service) error {
			return s.WriteUploadedFile("web", UploadRequest{Path: "target", OwnerID: &otherOwner}, strings.NewReader("new"), 3)
		}},
		{"upload with an invalid mode", false, func(s *Service) error {
			return s.WriteUploadedFile("web", UploadRequest{Path: "target", Mode: &invalidMode}, strings.NewReader("new"), 3)
		}},
		{"interrupted upload", false, func(s *Service) error {
			return s.WriteUploadedFile("web", UploadRequest{Path: "target"}, io.MultiReader(strings.NewReader("ne"), failingReader{}), 3)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.needsLimit && os.Getuid() == 0 {
				t.Skip("root can set any owner")
			}
			service, stack := rootGuardService(t)
			target := filepath.Join(stack, "target")
			writeWithMode(t, target, "old", 0o600)
			if err := test.write(service); err == nil {
				t.Fatal("write reported success")
			}
			requireFile(t, target, "old", 0o600)
			requireNoTemporaryFiles(t, stack)
		})
	}
}

func TestCreateOnlyRefusesNamesInUse(t *testing.T) {
	service, stack := rootGuardService(t)
	if err := os.Symlink("missing.txt", filepath.Join(stack, "dangling")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"docker-compose.yml", "data", "dangling"} {
		if err := service.WriteUploadedFile("web", UploadRequest{Path: path, CreateOnly: true}, strings.NewReader("new"), 3); !errors.Is(err, stackfile.ErrAlreadyExists) {
			t.Errorf("new upload %s: got %v", path, err)
		}
		if err := service.WriteFile("web", WriteFileRequest{Path: path, CreateOnly: true}); !errors.Is(err, stackfile.ErrAlreadyExists) {
			t.Errorf("new file %s: got %v", path, err)
		}
		if err := service.CreateDirectory("web", CreateDirectoryRequest{Path: path, CreateOnly: true}); !errors.Is(err, stackfile.ErrAlreadyExists) {
			t.Errorf("new directory %s: got %v", path, err)
		}
	}
	requireFile(t, filepath.Join(stack, "docker-compose.yml"), "x", 0o644)
	if _, err := os.Lstat(filepath.Join(stack, "missing.txt")); !os.IsNotExist(err) {
		t.Fatalf("created through the symlink: %v", err)
	}

	mode := "600"
	if err := service.WriteFile("web", WriteFileRequest{Path: "sub/new.txt", Content: "new", Mode: &mode, CreateOnly: true}); err != nil {
		t.Fatal(err)
	}
	requireFile(t, filepath.Join(stack, "sub", "new.txt"), "new", 0o600)
	if err := service.CreateDirectory("web", CreateDirectoryRequest{Path: "deep/er", CreateOnly: true}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(stack, "deep", "er")); err != nil || !info.IsDir() {
		t.Fatalf("directory not created: %v", err)
	}
}

func TestCreateOnlyStaysInsideTheStack(t *testing.T) {
	f := newContainmentFixture(t)
	f.symlink(t, f.other, "outside")
	if err := f.service.WriteFile("web", WriteFileRequest{Path: "outside/new.txt", CreateOnly: true}); err == nil {
		t.Error("file created in another stack")
	}
	if err := f.service.WriteUploadedFile("web", UploadRequest{Path: "outside/new.txt", CreateOnly: true}, strings.NewReader("new"), 3); err == nil {
		t.Error("file uploaded to another stack")
	}
	if err := f.service.CreateDirectory("web", CreateDirectoryRequest{Path: "outside/new", CreateOnly: true}); err == nil {
		t.Error("directory created in another stack")
	}
	f.requireOtherEntries(t, "victim.txt")
}

func TestDotsInsideANameAreNotTraversal(t *testing.T) {
	service, stack := rootGuardService(t)
	for _, name := range []string{"a..b.txt", "..hidden", "ends.."} {
		if err := service.WriteFile("web", WriteFileRequest{Path: name, Content: "x"}); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(stack, name)); err != nil {
			t.Errorf("%s not written: %v", name, err)
		}
	}
	for _, path := range []string{"..", "../escape", "data/../../escape", "/../escape"} {
		if err := service.WriteFile("web", WriteFileRequest{Path: path, Content: "x"}); err == nil {
			t.Errorf("%s accepted", path)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(stack), "escape")); !os.IsNotExist(err) {
		t.Fatalf("written outside the stack: %v", err)
	}
}
