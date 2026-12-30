package archive

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func selectionFixture(t *testing.T) string {
	t.Helper()
	web := t.TempDir()
	for _, name := range []string{
		".env", ".git/config", "app.log", "compose.yml",
		"site/.git/config", "site/.git/objects/ab", "site/.gitignore",
		"site/logs/nested.log", "site/index.html", "docs/logs/guide.txt",
	} {
		full := filepath.Join(web, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return web
}

func createSelection(t *testing.T, web, format string, includes, excludes []string) ([]string, error) {
	t.Helper()
	output := filepath.Join(web, "out."+format)
	err := NewService(testExtractBytes).CreateArchive(context.Background(), web, CreateOptions{
		Format: format, Compression: "none", OutputPath: "out." + format,
		IncludePaths: includes, ExcludePatterns: excludes,
	}, &recordingWriter{})
	if err != nil {
		if _, statErr := os.Lstat(output); !os.IsNotExist(statErr) {
			t.Errorf("a refused archive left %s behind", output)
		}
		return nil, err
	}
	names := tarNames
	if format == "zip" {
		names = zipNames
	}
	var files []string
	for _, name := range names(t, output) {
		if info, err := os.Stat(filepath.Join(web, name)); err == nil && !info.IsDir() {
			files = append(files, name)
		}
	}
	slices.Sort(files)
	return files, nil
}

func TestExcludedFilesAreLeftOut(t *testing.T) {
	everything := []string{
		".env", ".git/config", "app.log", "compose.yml", "docs/logs/guide.txt",
		"site/.git/config", "site/.git/objects/ab", "site/.gitignore",
		"site/index.html", "site/logs/nested.log",
	}
	for _, test := range []struct {
		name     string
		includes []string
		excludes []string
		leftOut  []string
	}{
		{"nothing", nil, nil, nil},
		{"a folder name anywhere", nil, []string{".git"}, []string{".git/config", "site/.git/config", "site/.git/objects/ab"}},
		{"a folder name with a trailing slash", nil, []string{".git/"}, []string{".git/config", "site/.git/config", "site/.git/objects/ab"}},
		{"a file pattern anywhere", nil, []string{"*.log"}, []string{"app.log", "site/logs/nested.log"}},
		{"a path from the stack folder", nil, []string{"site/logs"}, []string{"site/logs/nested.log"}},
		{"a path that only exists deeper", nil, []string{"./logs", "/logs"}, nil},
		{"a leading slash", nil, []string{"/.git"}, []string{".git/config"}},
		{"a pattern with a slash", nil, []string{"*/logs"}, []string{"docs/logs/guide.txt", "site/logs/nested.log"}},
		{"hidden files", nil, []string{".*"}, []string{".env", ".git/config", "site/.git/config", "site/.git/objects/ab", "site/.gitignore"}},
		{"an include inside an excluded folder", []string{"compose.yml", "site/.git/config"}, []string{".git"}, []string{
			".env", ".git/config", "app.log", "docs/logs/guide.txt", "site/.git/config", "site/.git/objects/ab",
			"site/.gitignore", "site/index.html", "site/logs/nested.log",
		}},
	} {
		for _, format := range []string{"tar", "zip"} {
			t.Run(test.name+" "+format, func(t *testing.T) {
				var want []string
				for _, name := range everything {
					if !slices.Contains(test.leftOut, name) {
						want = append(want, name)
					}
				}
				got, err := createSelection(t, selectionFixture(t), format, test.includes, test.excludes)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(got, want) {
					t.Errorf("packed %v, want %v", got, want)
				}
			})
		}
	}
}

func TestSelectionsThatCannotBeAppliedAreRefused(t *testing.T) {
	for _, test := range []struct {
		name, reason string
		includes     []string
		excludes     []string
	}{
		{"broken pattern", "logs[", nil, []string{".git", "logs["}},
		{"double star", "**/*.log", nil, []string{"**/*.log"}},
		{"empty pattern", "exclude pattern", nil, []string{""}},
		{"the stack folder", "exclude pattern", nil, []string{"./"}},
		{"outside the stack", "../other", nil, []string{"../other"}},
		{"missing include", "*.html", []string{"compose.yml", "*.html"}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := createSelection(t, selectionFixture(t), "tar", test.includes, test.excludes)
			if err == nil || !strings.Contains(err.Error(), test.reason) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestANewArchiveIsPrivate(t *testing.T) {
	for _, format := range []string{"tar", "zip"} {
		web := selectionFixture(t)
		if _, err := createSelection(t, web, format, nil, nil); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(filepath.Join(web, "out."+format))
		if err != nil || info.Mode() != 0o600 {
			t.Errorf("%s archive has mode %v %v", format, info.Mode(), err)
		}
	}
}
