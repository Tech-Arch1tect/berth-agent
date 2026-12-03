package files

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func withinTimeout(t *testing.T, call func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("call blocked on a special file")
		return nil
	}
}

func (f *containmentFixture) fifo(t *testing.T, name string) {
	t.Helper()
	if err := syscall.Mkfifo(filepath.Join(f.web, name), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSpecialFilesAreRefusedWithoutBlocking(t *testing.T) {
	f := newContainmentFixture(t)
	f.fifo(t, "pipe")
	f.symlink(t, "pipe", "pipe-link")

	for _, name := range []string{"pipe", "pipe-link"} {
		err := withinTimeout(t, func() error { _, err := f.service.ReadFile("web", name); return err })
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("read %s: got %v", name, err)
		}

		err = withinTimeout(t, func() error {
			file, _, err := f.service.OpenFile("web", name)
			if file != nil {
				_ = file.Close()
			}
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("download %s: got %v", name, err)
		}

		err = withinTimeout(t, func() error {
			return f.service.Copy("web", CopyRequest{SourcePath: name, TargetPath: "copy-of-" + name})
		})
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("copy %s: got %v", name, err)
		}
		if _, err := os.Lstat(filepath.Join(f.web, "copy-of-"+name)); err == nil {
			t.Errorf("copy of %s created a target", name)
		}
	}
}

func TestDirectoryCopySkipsSpecialFiles(t *testing.T) {
	f := newContainmentFixture(t)
	if err := os.WriteFile(filepath.Join(f.web, "data", "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(f.web, "data", "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := withinTimeout(t, func() error {
		return f.service.Copy("web", CopyRequest{SourcePath: "data", TargetPath: "data-copy"})
	})
	if err != nil {
		t.Fatal(err)
	}
	if content, err := os.ReadFile(filepath.Join(f.web, "data-copy", "keep.txt")); err != nil || string(content) != "keep" {
		t.Fatalf("regular file not copied: %q %v", content, err)
	}
	if _, err := os.Lstat(filepath.Join(f.web, "data-copy", "pipe")); err == nil {
		t.Fatal("special file was copied")
	}
}

func TestCopyRefusesToCopyIntoItself(t *testing.T) {
	for _, target := range []string{"data", "data/sub", "data/sub/deeper", "./data/sub"} {
		t.Run(target, func(t *testing.T) {
			f := newContainmentFixture(t)
			err := f.service.Copy("web", CopyRequest{SourcePath: "data", TargetPath: target})
			if err == nil || !strings.Contains(err.Error(), "into itself") {
				t.Fatalf("got %v", err)
			}
			entries, err := os.ReadDir(filepath.Join(f.web, "data"))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("copy created %d entries", len(entries))
			}
		})
	}
}

func TestCopyAllowsSiblingWithSharedPrefix(t *testing.T) {
	f := newContainmentFixture(t)
	if err := f.service.Copy("web", CopyRequest{SourcePath: "data", TargetPath: "data2"}); err != nil {
		t.Fatal(err)
	}
}

func TestCopyRefusesToCopyIntoItselfThroughASymlink(t *testing.T) {
	for _, test := range []struct{ source, target string }{
		{"linkdir", "data/sub"},
		{"linkdir", "data/sub/deeper"},
		{"data", "linkdir/sub"},
		{"linkdir", "linkdir/sub"},
	} {
		t.Run(test.source+" to "+test.target, func(t *testing.T) {
			f := newContainmentFixture(t)
			f.symlink(t, "data", "linkdir")
			err := withinTimeout(t, func() error {
				return f.service.Copy("web", CopyRequest{SourcePath: test.source, TargetPath: test.target})
			})
			if err == nil || !strings.Contains(err.Error(), "into itself") {
				t.Fatalf("got %v", err)
			}
			entries, err := os.ReadDir(filepath.Join(f.web, "data"))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("copy created %d entries", len(entries))
			}
		})
	}
}
