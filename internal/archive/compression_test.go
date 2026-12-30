package archive

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractionGoesByContentNotByName(t *testing.T) {
	for _, test := range []struct{ name, format, compression, output string }{
		{"compressed tar with a tar name", "tar", "gzip", "a.tar"},
		{"plain tar with a tar name", "tar", "none", "a.tar"},
		{"compressed tar with a tar.gz name", "tar.gz", "", "a.tar.gz"},
		{"plain tar with a tar.gz name", "tar", "none", "a.tar.gz"},
		{"compressed tar with a tgz name", "tar.gz", "", "a.tgz"},
		{"compressed tar with an upper case name", "tar.gz", "", "A.TGZ"},
	} {
		t.Run(test.name, func(t *testing.T) {
			web := selectionFixture(t)
			service := NewService(testExtractBytes)
			if err := service.CreateArchive(context.Background(), web, CreateOptions{
				Format: test.format, Compression: test.compression, OutputPath: test.output, IncludePaths: []string{"site"},
			}, &recordingWriter{}); err != nil {
				t.Fatal(err)
			}
			if err := service.ExtractArchive(context.Background(), web, ExtractOptions{
				ArchivePath: test.output, DestinationPath: "restored", CreateDirs: true,
			}, &recordingWriter{}); err != nil {
				t.Fatal(err)
			}
			if content, err := os.ReadFile(filepath.Join(web, "restored", "site", "index.html")); err != nil || string(content) != "x" {
				t.Fatalf("extracted %q %v", content, err)
			}
		})
	}
}

func TestExtractionRefusesFilesThatAreNotArchives(t *testing.T) {
	for name, content := range map[string]string{
		"empty.tar.gz": "", "short.tar": "x", "text.tar": "not an archive, only some text", "broken.tar.gz": "\x1f\x8bbroken",
	} {
		web := t.TempDir()
		if err := os.WriteFile(filepath.Join(web, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := NewService(testExtractBytes).ExtractArchive(context.Background(), web, ExtractOptions{ArchivePath: name}, &recordingWriter{}); err == nil {
			t.Errorf("%s was reported as extracted", name)
		}
	}
}
