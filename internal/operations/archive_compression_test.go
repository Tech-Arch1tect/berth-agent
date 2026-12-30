package operations

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tech-arch1tect/berth-agent/internal/archive"
)

type silentWriter struct{}

func (silentWriter) WriteMessage(string, string) {}
func (silentWriter) WriteError(string)           {}
func (silentWriter) WriteStdout(string)          {}

func TestArchivesAreCompressedOnlyWhenAsked(t *testing.T) {
	for _, test := range []struct {
		name    string
		options []string
		gzipped bool
	}{
		{"tar", []string{"--format", "tar"}, false},
		{"tar without compression", []string{"--format", "tar", "--compression", "none"}, false},
		{"tar with gzip", []string{"--format", "tar", "--compression", "gzip"}, true},
		{"tar.gz", []string{"--format", "tar.gz"}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			stack := t.TempDir()
			if err := os.WriteFile(filepath.Join(stack, "a.txt"), []byte("a"), 0o644); err != nil {
				t.Fatal(err)
			}
			service := &Service{archiveService: archive.NewService(1 << 20)}
			operation := &Operation{Request: OperationRequest{Options: append(test.options, "--output", "out")}}
			if err := service.handleCreateArchive(context.Background(), operation, stack, silentWriter{}); err != nil {
				t.Fatal(err)
			}
			content, err := os.ReadFile(filepath.Join(stack, "out"))
			if err != nil {
				t.Fatal(err)
			}
			if gzipped := bytes.HasPrefix(content, []byte{0x1f, 0x8b}); gzipped != test.gzipped {
				t.Errorf("gzipped %v, want %v", gzipped, test.gzipped)
			}
		})
	}
}
