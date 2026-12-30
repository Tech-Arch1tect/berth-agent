package files

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRecursiveChmodKeepsFoldersOpenable(t *testing.T) {
	for _, test := range []struct {
		mode         string
		file, folder os.FileMode
	}{
		{"644", 0o644, 0o755},
		{"640", 0o640, 0o750},
		{"600", 0o600, 0o700},
		{"755", 0o755, 0o755},
	} {
		t.Run(test.mode, func(t *testing.T) {
			service, stack := rootGuardService(t)
			inner := filepath.Join(stack, "site", "inner")
			if err := os.MkdirAll(inner, 0o755); err != nil {
				t.Fatal(err)
			}
			writeWithMode(t, filepath.Join(inner, "run.sh"), "x", 0o755)
			if err := service.Chmod("web", ChmodRequest{Path: "site", Mode: test.mode, Recursive: true}); err != nil {
				t.Fatal(err)
			}
			requireFile(t, filepath.Join(inner, "run.sh"), "x", test.file)
			for _, folder := range []string{inner, filepath.Dir(inner)} {
				if info, err := os.Stat(folder); err != nil || info.Mode().Perm() != test.folder {
					t.Errorf("%s has %v %v, want %v", folder, info.Mode().Perm(), err, test.folder)
				}
			}
		})
	}
}

func TestChmodOfASingleFolderIsExact(t *testing.T) {
	service, stack := rootGuardService(t)
	folder := filepath.Join(stack, "site")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := service.Chmod("web", ChmodRequest{Path: "site", Mode: "644"}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(folder); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("got %v %v", info.Mode().Perm(), err)
	}
}
