package archive

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testExtractBytes = 1 << 30

type limitEntry struct {
	name    string
	content string
}

func writeLimitArchive(t *testing.T, web, format string, entries []limitEntry) string {
	t.Helper()
	name := "limits." + format
	var buffer bytes.Buffer
	if format == "tar" {
		writer := tar.NewWriter(&buffer)
		for _, entry := range entries {
			if err := writer.WriteHeader(&tar.Header{Name: entry.name, Mode: 0o644, Size: int64(len(entry.content)), Typeflag: tar.TypeReg}); err != nil {
				t.Fatal(err)
			}
			if _, err := writer.Write([]byte(entry.content)); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		writer := zip.NewWriter(&buffer)
		for _, entry := range entries {
			w, err := writer.Create(entry.name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte(entry.content)); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(web, name), buffer.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestExtractionStopsAtTheByteLimit(t *testing.T) {
	for _, format := range []string{"tar", "zip"} {
		t.Run(format, func(t *testing.T) {
			_, web := archiveFixture(t)
			name := writeLimitArchive(t, web, format, []limitEntry{
				{"first.txt", "0123456789"},
				{"big.txt", strings.Repeat("a", 100000)},
				{"after.txt", "never"},
			})
			err := NewService(1000).ExtractArchive(context.Background(), web, ExtractOptions{ArchivePath: name, DestinationPath: "dest"}, &recordingWriter{})
			if err == nil || !strings.Contains(err.Error(), "1000 bytes") {
				t.Fatalf("got %v", err)
			}
			if content, err := os.ReadFile(filepath.Join(web, "dest", "first.txt")); err != nil || string(content) != "0123456789" {
				t.Fatalf("earlier file not kept: %q %v", content, err)
			}
			if _, err := os.Stat(filepath.Join(web, "dest", "big.txt")); err == nil {
				t.Fatal("cut-off file left behind")
			}
			if _, err := os.Stat(filepath.Join(web, "dest", "after.txt")); err == nil {
				t.Fatal("extraction continued after the limit")
			}
		})
	}
}

func TestExtractionAcceptsExactlyTheByteLimit(t *testing.T) {
	for _, format := range []string{"tar", "zip"} {
		t.Run(format, func(t *testing.T) {
			_, web := archiveFixture(t)
			name := writeLimitArchive(t, web, format, []limitEntry{{"a.txt", "0123456789"}, {"b.txt", "0123456789"}})
			if err := NewService(20).ExtractArchive(context.Background(), web, ExtractOptions{ArchivePath: name, DestinationPath: "dest"}, &recordingWriter{}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func emptyEntries(count int) []limitEntry {
	entries := make([]limitEntry, count)
	for i := range entries {
		entries[i] = limitEntry{name: fmt.Sprintf("f%d.txt", i)}
	}
	return entries
}

func TestExtractionStopsAtTheEntryLimit(t *testing.T) {
	for _, format := range []string{"tar", "zip"} {
		t.Run(format, func(t *testing.T) {
			_, web := archiveFixture(t)
			name := writeLimitArchive(t, web, format, emptyEntries(MaxExtractEntries+1))
			err := NewService(testExtractBytes).ExtractArchive(context.Background(), web, ExtractOptions{ArchivePath: name, DestinationPath: "dest"}, &recordingWriter{})
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d entries", MaxExtractEntries)) {
				t.Fatalf("got %v", err)
			}
			if _, err := os.Stat(filepath.Join(web, "dest", "f0.txt")); err != nil {
				t.Fatalf("earlier file not kept: %v", err)
			}
			if _, err := os.Stat(filepath.Join(web, "dest", fmt.Sprintf("f%d.txt", MaxExtractEntries))); err == nil {
				t.Fatal("extraction continued after the entry limit")
			}
		})
	}
}

func TestExtractionAcceptsExactlyTheEntryLimit(t *testing.T) {
	_, web := archiveFixture(t)
	name := writeLimitArchive(t, web, "tar", emptyEntries(MaxExtractEntries))
	if err := NewService(testExtractBytes).ExtractArchive(context.Background(), web, ExtractOptions{ArchivePath: name, DestinationPath: "dest"}, &recordingWriter{}); err != nil {
		t.Fatal(err)
	}
}
