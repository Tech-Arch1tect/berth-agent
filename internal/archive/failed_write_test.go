package archive

import (
	"context"
	"math/rand/v2"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const ownProcess = "BERTH_ARCHIVE_TEST_PROCESS"

func rerunInOwnProcess(t *testing.T) bool {
	t.Helper()
	if os.Getenv(ownProcess) != "" {
		return false
	}
	command := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	command.Env = append(os.Environ(), ownProcess+"=1")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	return true
}

func limitFileSize(t *testing.T, bytes int64) {
	t.Helper()
	signal.Ignore(syscall.SIGXFSZ)
	var before syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &before); err != nil {
		t.Fatal(err)
	}
	limited := before
	limited.Cur = uint64(bytes)
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limited); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &before); err != nil {
			t.Fatal(err)
		}
	})
}

func randomContent(size int) string {
	content := make([]byte, size)
	_, _ = rand.NewChaCha8([32]byte{}).Read(content)
	return string(content)
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		full := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func requireEntries(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Errorf("folder has %v, want %v", names, want)
	}
}

func TestAnArchiveThatCannotBeFinishedFailsAndIsRemoved(t *testing.T) {
	if rerunInOwnProcess(t) {
		return
	}
	for _, format := range []string{"tar", "tar.gz", "zip"} {
		for _, missing := range []int64{1, 30, 20000} {
			t.Run(format, func(t *testing.T) {
				web := t.TempDir()
				writeFiles(t, web, map[string]string{"data.bin": randomContent(60_000)})
				create := func(ctx context.Context) error {
					return NewService(testExtractBytes).CreateArchive(ctx, web, CreateOptions{Format: format, OutputPath: "out"}, &recordingWriter{})
				}
				if err := create(context.Background()); err != nil {
					t.Fatal(err)
				}
				output := filepath.Join(web, "out")
				complete, err := os.Stat(output)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(output); err != nil {
					t.Fatal(err)
				}

				limitFileSize(t, complete.Size()-missing)
				if err := create(context.Background()); err == nil {
					t.Error("a cut-off archive was reported as complete")
				}
				requireEntries(t, web, "data.bin")
			})
		}
	}
}

func TestACancelledArchiveIsRemoved(t *testing.T) {
	web := t.TempDir()
	writeFiles(t, web, map[string]string{"data.bin": "x"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := NewService(testExtractBytes).CreateArchive(ctx, web, CreateOptions{Format: "zip", OutputPath: "out"}, &recordingWriter{}); err == nil {
		t.Error("a cancelled archive was reported as complete")
	}
	requireEntries(t, web, "data.bin")
}

func TestAFileThatCannotBeExtractedKeepsTheOriginal(t *testing.T) {
	if rerunInOwnProcess(t) {
		return
	}
	for _, format := range []string{"tar", "zip"} {
		for _, overwrite := range []bool{true, false} {
			t.Run(format, func(t *testing.T) {
				web := t.TempDir()
				name := writeLimitArchive(t, web, format, []limitEntry{
					{"first.txt", "first"}, {"data.bin", randomContent(60_000)}, {"last.txt", "last"},
				})
				want := []string{"first.txt"}
				if overwrite {
					writeFiles(t, web, map[string]string{"out/data.bin": "precious"})
					want = []string{"data.bin", "first.txt"}
				}
				limitFileSize(t, 20_000)
				err := NewService(testExtractBytes).ExtractArchive(context.Background(), web, ExtractOptions{
					ArchivePath: name, DestinationPath: "out", Overwrite: overwrite,
				}, &recordingWriter{})
				if err == nil || !strings.Contains(err.Error(), "data.bin") {
					t.Errorf("got %v", err)
				}
				requireEntries(t, filepath.Join(web, "out"), want...)
				if overwrite {
					if content, err := os.ReadFile(filepath.Join(web, "out", "data.bin")); err != nil || string(content) != "precious" {
						t.Errorf("original is now %d bytes, %v", len(content), err)
					}
				}
			})
		}
	}
}

func TestTheByteLimitKeepsTheOriginal(t *testing.T) {
	web := t.TempDir()
	name := writeLimitArchive(t, web, "zip", []limitEntry{{"data.bin", strings.Repeat("a", 5000)}})
	writeFiles(t, web, map[string]string{"out/data.bin": "precious"})
	if err := NewService(1000).ExtractArchive(context.Background(), web, ExtractOptions{ArchivePath: name, DestinationPath: "out", Overwrite: true}, &recordingWriter{}); err == nil {
		t.Error("the limit was not applied")
	}
	if content, err := os.ReadFile(filepath.Join(web, "out", "data.bin")); err != nil || string(content) != "precious" {
		t.Errorf("original is now %d bytes, %v", len(content), err)
	}
}

func TestOverwritingKeepsPermissionsAndLinks(t *testing.T) {
	web := t.TempDir()
	name := writeLimitArchive(t, web, "tar", []limitEntry{{"secret", "new"}, {"link", "through"}})
	writeFiles(t, web, map[string]string{"out/secret": "old", "out/real": "old"})
	link := filepath.Join(web, "out", "link")
	if err := os.Symlink("real", link); err != nil {
		t.Fatal(err)
	}
	if err := NewService(testExtractBytes).ExtractArchive(context.Background(), web, ExtractOptions{ArchivePath: name, DestinationPath: "out", Overwrite: true}, &recordingWriter{}); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{"secret": "new", "real": "through"} {
		path := filepath.Join(web, "out", file)
		content, err := os.ReadFile(path)
		if err != nil || string(content) != want {
			t.Errorf("%s has %q %v", file, content, err)
		}
		if info, err := os.Lstat(path); err != nil || info.Mode() != 0o600 {
			t.Errorf("%s has mode %v %v", file, info.Mode(), err)
		}
	}
	if target, err := os.Readlink(link); err != nil || target != "real" {
		t.Errorf("link now points to %q %v", target, err)
	}
}

func TestAFileNeverReplacesAFolder(t *testing.T) {
	web := t.TempDir()
	name := writeLimitArchive(t, web, "zip", []limitEntry{{"data", "file"}})
	writeFiles(t, web, map[string]string{"out/data/keep.txt": "keep"})
	err := NewService(testExtractBytes).ExtractArchive(context.Background(), web, ExtractOptions{ArchivePath: name, DestinationPath: "out", Overwrite: true}, &recordingWriter{})
	if err == nil || !strings.Contains(err.Error(), "data") {
		t.Errorf("got %v", err)
	}
	requireEntries(t, filepath.Join(web, "out"), "data")
	requireEntries(t, filepath.Join(web, "out", "data"), "keep.txt")
}
