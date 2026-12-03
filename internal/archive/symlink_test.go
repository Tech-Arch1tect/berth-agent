package archive

import (
	"archive/tar"
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const victimContent = "victim"

func twoStacks(t *testing.T) (web, other string) {
	t.Helper()
	stacks := t.TempDir()
	web = filepath.Join(stacks, "web")
	other = filepath.Join(stacks, "other")
	for _, dir := range []string{web, other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(other, "victim.txt"), []byte(victimContent), 0o644); err != nil {
		t.Fatal(err)
	}
	return web, other
}

func writeArchive(t *testing.T, path, name, body string) {
	t.Helper()
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if strings.HasSuffix(path, ".zip") {
		writer := zip.NewWriter(out)
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		return
	}
	writer := tar.NewWriter(out)
	if err := writer.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
}

func assertVictimIntact(t *testing.T, other string) {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(other, "victim.txt"))
	if err != nil || string(content) != victimContent {
		t.Fatalf("victim changed: %q %v", content, err)
	}
}

func TestExtractionRefusesSymlinksLeavingTheStack(t *testing.T) {
	for _, archiveName := range []string{"in.tar", "in.zip"} {
		for _, test := range []struct {
			name      string
			entry     string
			plant     func(web, other string) error
			overwrite bool
		}{
			{"symlinked target", "data/x", func(web, other string) error {
				return os.Symlink(filepath.Join(other, "victim.txt"), filepath.Join(web, "data", "x"))
			}, true},
			{"symlinked target without overwrite", "data/x", func(web, other string) error {
				return os.Symlink(filepath.Join(other, "victim.txt"), filepath.Join(web, "data", "x"))
			}, false},
			{"dangling symlinked target", "data/x", func(web, other string) error {
				return os.Symlink(filepath.Join(other, "created.txt"), filepath.Join(web, "data", "x"))
			}, true},
			{"symlinked parent", "data/x", func(web, other string) error {
				return os.Symlink(other, filepath.Join(web, "data"))
			}, true},
		} {
			t.Run(archiveName+" "+test.name, func(t *testing.T) {
				web, other := twoStacks(t)
				if err := os.MkdirAll(filepath.Join(web, "data"), 0o755); err != nil {
					t.Fatal(err)
				}
				if test.name == "symlinked parent" {
					if err := os.Remove(filepath.Join(web, "data")); err != nil {
						t.Fatal(err)
					}
				}
				if err := test.plant(web, other); err != nil {
					t.Fatal(err)
				}
				writeArchive(t, filepath.Join(web, archiveName), test.entry, "attacker")
				writer := &recordingWriter{}
				_ = NewService(testExtractBytes).ExtractArchive(context.Background(), web, ExtractOptions{ArchivePath: archiveName, Overwrite: test.overwrite}, writer)
				assertVictimIntact(t, other)
				entries, err := os.ReadDir(other)
				if err != nil || len(entries) != 1 {
					t.Fatalf("other stack gained files: %v %v", entries, err)
				}
				if !strings.Contains(strings.Join(writer.lines, "\n"), "Extracted 0 files") {
					t.Fatalf("unexpected output %v", writer.lines)
				}
			})
		}
	}
}

func TestExtractionFollowsSymlinksInsideTheStack(t *testing.T) {
	for _, archiveName := range []string{"in.tar", "in.zip"} {
		t.Run(archiveName, func(t *testing.T) {
			web, _ := twoStacks(t)
			if err := os.MkdirAll(filepath.Join(web, "real"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("real", filepath.Join(web, "alias")); err != nil {
				t.Fatal(err)
			}
			writeArchive(t, filepath.Join(web, archiveName), "alias/x", "inside")
			if err := NewService(testExtractBytes).ExtractArchive(context.Background(), web, ExtractOptions{ArchivePath: archiveName}, &recordingWriter{}); err != nil {
				t.Fatal(err)
			}
			content, err := os.ReadFile(filepath.Join(web, "real", "x"))
			if err != nil || string(content) != "inside" {
				t.Fatalf("entry not extracted through the inner symlink: %q %v", content, err)
			}
		})
	}
}

func TestArchiveCreationLeavesOutSymlinksToOtherStacks(t *testing.T) {
	for _, format := range []string{"tar", "zip"} {
		t.Run(format, func(t *testing.T) {
			web, other := twoStacks(t)
			if err := os.WriteFile(filepath.Join(web, "own.txt"), []byte("own"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(other, "victim.txt"), filepath.Join(web, "link.txt")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(other, filepath.Join(web, "linkdir")); err != nil {
				t.Fatal(err)
			}
			output := "out." + format
			if err := NewService(testExtractBytes).CreateArchive(context.Background(), web, CreateOptions{Format: format, Compression: "none", OutputPath: output}, &recordingWriter{}); err != nil {
				t.Fatal(err)
			}
			names := tarNames
			if format == "zip" {
				names = zipNames
			}
			joined := strings.Join(names(t, filepath.Join(web, output)), ",")
			if !strings.Contains(joined, "own.txt") || strings.Contains(joined, "victim.txt") || strings.Contains(joined, "link") {
				t.Fatalf("archive entries %s", joined)
			}
		})
	}
}

func TestArchiveCreationRefusesAnOutputThroughASymlinkedFile(t *testing.T) {
	web, other := twoStacks(t)
	if err := os.Symlink(filepath.Join(other, "victim.txt"), filepath.Join(web, "out.tar")); err != nil {
		t.Fatal(err)
	}
	if err := NewService(testExtractBytes).CreateArchive(context.Background(), web, CreateOptions{Format: "tar", Compression: "none", OutputPath: "out.tar"}, &recordingWriter{}); err == nil {
		t.Fatal("archive written through a symlink leaving the stack")
	}
	assertVictimIntact(t, other)
}
