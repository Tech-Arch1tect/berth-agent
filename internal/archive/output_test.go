package archive

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveCreationRefusesAnExistingOutput(t *testing.T) {
	for _, format := range []string{"tar", "zip"} {
		t.Run(format, func(t *testing.T) {
			_, web := archiveFixture(t)
			compose := filepath.Join(web, "docker-compose.yml")
			before, err := os.ReadFile(compose)
			if err != nil {
				t.Fatal(err)
			}

			err = NewService(testExtractBytes).CreateArchive(context.Background(), web, CreateOptions{Format: format, Compression: "none", OutputPath: "docker-compose.yml"}, &recordingWriter{})
			if err == nil || !strings.Contains(err.Error(), "docker-compose.yml already exists") {
				t.Fatalf("expected the existing output to be refused, got %v", err)
			}
			after, err := os.ReadFile(compose)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Fatalf("existing file was changed: %q", after)
			}

			if err := NewService(testExtractBytes).CreateArchive(context.Background(), web, CreateOptions{Format: format, Compression: "none", OutputPath: "fresh." + format}, &recordingWriter{}); err != nil {
				t.Fatalf("a new output was refused: %v", err)
			}
		})
	}
}
