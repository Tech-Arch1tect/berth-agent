package archive

import (
	"archive/tar"
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type recordingWriter struct{ lines []string }

func (w *recordingWriter) WriteMessage(_, data string) { w.lines = append(w.lines, data) }
func (w *recordingWriter) WriteError(data string)      { w.lines = append(w.lines, data) }
func (w *recordingWriter) WriteStdout(data string)     { w.lines = append(w.lines, data) }

func archiveFixture(t *testing.T) (stacks, web string) {
	t.Helper()
	stacks = t.TempDir()
	web = filepath.Join(stacks, "web")
	for dir, files := range map[string]map[string]string{
		"web":       {"docker-compose.yml": "services: {}", "data/keep.txt": "keep"},
		"web2":      {"secret.txt": "sibling secret"},
		"elsewhere": {"host.txt": "host secret"},
	} {
		for name, content := range files {
			full := filepath.Join(stacks, dir, name)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Symlink(filepath.Join(stacks, "elsewhere"), filepath.Join(web, "out")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(stacks, "elsewhere", "host.txt"), filepath.Join(web, "data", "leak.txt")); err != nil {
		t.Fatal(err)
	}
	return stacks, web
}

func tarNames(t *testing.T, archive string) []string {
	t.Helper()
	file, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var names []string
	reader := tar.NewReader(file)
	for {
		header, err := reader.Next()
		if err != nil {
			return names
		}
		names = append(names, header.Name)
	}
}

func TestArchivePathsOutsideTheStackAreRefused(t *testing.T) {
	for _, test := range []struct {
		name string
		run  func(s *Service, web string) error
	}{
		{"include parent", func(s *Service, web string) error {
			return s.CreateArchive(context.Background(), web, CreateOptions{Format: "tar", Compression: "none", OutputPath: "a.tar", IncludePaths: []string{"../elsewhere"}}, &recordingWriter{})
		}},
		{"include sibling with shared prefix", func(s *Service, web string) error {
			return s.CreateArchive(context.Background(), web, CreateOptions{Format: "tar", Compression: "none", OutputPath: "a.tar", IncludePaths: []string{"../web2"}}, &recordingWriter{})
		}},
		{"include through symlink", func(s *Service, web string) error {
			return s.CreateArchive(context.Background(), web, CreateOptions{Format: "tar", Compression: "none", OutputPath: "a.tar", IncludePaths: []string{"out"}}, &recordingWriter{})
		}},
		{"output in sibling with shared prefix", func(s *Service, web string) error {
			return s.CreateArchive(context.Background(), web, CreateOptions{Format: "tar", Compression: "none", OutputPath: "../web2/a.tar"}, &recordingWriter{})
		}},
		{"output through symlink", func(s *Service, web string) error {
			return s.CreateArchive(context.Background(), web, CreateOptions{Format: "tar", Compression: "none", OutputPath: "out/a.tar"}, &recordingWriter{})
		}},
		{"extract destination in sibling", func(s *Service, web string) error {
			return s.ExtractArchive(context.Background(), web, ExtractOptions{ArchivePath: "x.tar", DestinationPath: "../web2"}, &recordingWriter{})
		}},
		{"extract destination through symlink", func(s *Service, web string) error {
			return s.ExtractArchive(context.Background(), web, ExtractOptions{ArchivePath: "x.tar", DestinationPath: "out"}, &recordingWriter{})
		}},
		{"extract archive from sibling", func(s *Service, web string) error {
			return s.ExtractArchive(context.Background(), web, ExtractOptions{ArchivePath: "../web2/x.tar"}, &recordingWriter{})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			stacks, web := archiveFixture(t)
			if err := os.WriteFile(filepath.Join(web, "x.tar"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stacks, "web2", "x.tar"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			err := test.run(NewService(testExtractBytes), web)
			if !errors.Is(err, ErrOutsideStack) {
				t.Fatalf("not refused: %v", err)
			}
			if _, statErr := os.Stat(filepath.Join(stacks, "web2", "a.tar")); statErr == nil {
				t.Fatal("archive written into the sibling stack")
			}
			if _, statErr := os.Stat(filepath.Join(web, "a.tar")); statErr == nil {
				t.Fatal("archive created despite the refusal")
			}
		})
	}
}

func TestArchiveCreationSkipsSymlinkedFiles(t *testing.T) {
	_, web := archiveFixture(t)
	writer := &recordingWriter{}
	if err := NewService(testExtractBytes).CreateArchive(context.Background(), web, CreateOptions{Format: "tar", Compression: "none", OutputPath: "a.tar", IncludePaths: []string{"data"}}, writer); err != nil {
		t.Fatal(err)
	}
	names := strings.Join(tarNames(t, filepath.Join(web, "a.tar")), ",")
	if !strings.Contains(names, "data/keep.txt") || strings.Contains(names, "leak.txt") {
		t.Fatalf("archive entries %s", names)
	}
}

func TestExtractionStaysInsideTheDestination(t *testing.T) {
	stacks, web := archiveFixture(t)
	archive := filepath.Join(web, "evil.tar")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(file)
	for _, entry := range []struct {
		name, body string
		kind       byte
	}{
		{"../web2/planted.txt", "x", tar.TypeReg},
		{"out/planted.txt", "x", tar.TypeReg},
		{"link", "", tar.TypeSymlink},
		{"fine/ok.txt", "ok", tar.TypeReg},
	} {
		header := &tar.Header{Name: entry.name, Mode: 0o644, Size: int64(len(entry.body)), Typeflag: entry.kind, Linkname: "/etc/passwd"}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(entry.body)); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	file.Close()
	if err := NewService(testExtractBytes).ExtractArchive(context.Background(), web, ExtractOptions{ArchivePath: "evil.tar", DestinationPath: "."}, &recordingWriter{}); err != nil {
		t.Fatal(err)
	}
	for _, escaped := range []string{filepath.Join(stacks, "web2", "planted.txt"), filepath.Join(stacks, "elsewhere", "planted.txt")} {
		if _, err := os.Stat(escaped); err == nil {
			t.Fatalf("extracted outside the destination: %s", escaped)
		}
	}
	if _, err := os.Lstat(filepath.Join(web, "link")); err == nil {
		t.Fatal("symlink entry extracted")
	}
	if content, err := os.ReadFile(filepath.Join(web, "fine", "ok.txt")); err != nil || string(content) != "ok" {
		t.Fatalf("normal entry not extracted: %q %v", content, err)
	}
}

func TestArchiveLeavesOutItsOwnOutput(t *testing.T) {
	for _, test := range []struct {
		format, output string
		names          func(t *testing.T, path string) []string
	}{
		{"tar", "self.tar", tarNames},
		{"zip", "self.zip", zipNames},
	} {
		t.Run(test.format, func(t *testing.T) {
			_, web := archiveFixture(t)
			if err := NewService(testExtractBytes).CreateArchive(context.Background(), web, CreateOptions{Format: test.format, Compression: "none", OutputPath: test.output}, &recordingWriter{}); err != nil {
				t.Fatal(err)
			}
			names := strings.Join(test.names(t, filepath.Join(web, test.output)), ",")
			if strings.Contains(names, test.output) || !strings.Contains(names, "docker-compose.yml") || strings.Contains(names, "host.txt") {
				t.Fatalf("archive entries %s", names)
			}
		})
	}
}

func zipNames(t *testing.T, archive string) []string {
	t.Helper()
	reader, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var names []string
	for _, file := range reader.File {
		names = append(names, file.Name)
	}
	return names
}
