package archive

import (
	"archive/tar"
	"archive/zip"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var specialBitEntries = []struct {
	name string
	mode fs.FileMode
	want fs.FileMode
}{
	{"setuid", 0o755 | fs.ModeSetuid, 0o755},
	{"setgid", 0o755 | fs.ModeSetgid, 0o755},
	{"both", 0o755 | fs.ModeSetuid | fs.ModeSetgid, 0o755},
	{"plain", 0o640, 0o640},
}

func writeTarWithSpecialBits(t *testing.T, path string) {
	t.Helper()
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	writer := tar.NewWriter(out)
	for _, entry := range specialBitEntries {
		header, err := tar.FileInfoHeader(fakeInfo{entry.name, entry.mode}, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
	}
	header, err := tar.FileInfoHeader(fakeInfo{"sticky", fs.ModeDir | fs.ModeSticky | 0o755}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteHeader(header); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeZipWithSpecialBits(t *testing.T, path string) {
	t.Helper()
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	writer := zip.NewWriter(out)
	for _, entry := range specialBitEntries {
		header := &zip.FileHeader{Name: entry.name}
		header.SetMode(entry.mode)
		if _, err := writer.CreateHeader(header); err != nil {
			t.Fatal(err)
		}
	}
	header := &zip.FileHeader{Name: "sticky/"}
	header.SetMode(fs.ModeDir | fs.ModeSticky | 0o755)
	if _, err := writer.CreateHeader(header); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
}

type fakeInfo struct {
	name string
	mode fs.FileMode
}

func (f fakeInfo) Name() string       { return f.name }
func (f fakeInfo) Size() int64        { return 0 }
func (f fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeInfo) Sys() any           { return nil }

func TestExtractionKeepsOnlyPermissionBits(t *testing.T) {
	for _, archiveName := range []string{"special.tar", "special.zip"} {
		_, web := archiveFixture(t)
		archivePath := filepath.Join(web, archiveName)
		if filepath.Ext(archiveName) == ".tar" {
			writeTarWithSpecialBits(t, archivePath)
		} else {
			writeZipWithSpecialBits(t, archivePath)
		}
		if err := NewService(testExtractBytes).ExtractArchive(context.Background(), web, ExtractOptions{ArchivePath: archiveName, DestinationPath: "extracted"}, &recordingWriter{}); err != nil {
			t.Fatal(err)
		}
		for _, entry := range specialBitEntries {
			info, err := os.Stat(filepath.Join(web, "extracted", entry.name))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode() != entry.want {
				t.Errorf("%s %s: mode %v, want %v", archiveName, entry.name, info.Mode(), entry.want)
			}
		}
		info, err := os.Stat(filepath.Join(web, "extracted", "sticky"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode()&fs.ModeSticky != 0 {
			t.Errorf("%s: directory kept the sticky bit: %v", archiveName, info.Mode())
		}
	}
}
