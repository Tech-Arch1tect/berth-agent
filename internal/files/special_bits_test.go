package files

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestCopyKeepsOnlyPermissionBits(t *testing.T) {
	service, stack := rootGuardService(t)
	if err := os.MkdirAll(filepath.Join(stack, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]fs.FileMode{"setuid": 0o4755, "plain": 0o640} {
		path := filepath.Join(stack, "src", name)
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, fs.FileMode(mode&0o777)|specialBits(mode)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(stack, "src"), 0o755|fs.ModeSetgid|fs.ModeSticky); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(filepath.Join(stack, "src", "setuid")); info.Mode()&fs.ModeSetuid == 0 {
		t.Skip("this filesystem does not keep setuid bits")
	}

	if err := service.Copy("web", CopyRequest{SourcePath: "src/setuid", TargetPath: "setuid-copy"}); err != nil {
		t.Fatal(err)
	}
	if err := service.Copy("web", CopyRequest{SourcePath: "src", TargetPath: "src-copy"}); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]fs.FileMode{
		"setuid-copy":     0o755,
		"src-copy/setuid": 0o755,
		"src-copy/plain":  0o640,
		"src-copy":        fs.ModeDir | 0o755,
	} {
		info, err := os.Stat(filepath.Join(stack, path))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != want {
			t.Errorf("%s: mode %v, want %v", path, info.Mode(), want)
		}
	}
}

func specialBits(mode fs.FileMode) fs.FileMode {
	if mode&0o4000 != 0 {
		return fs.ModeSetuid
	}
	return 0
}
