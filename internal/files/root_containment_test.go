package files

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

const victimContent = "victim"

type containmentFixture struct {
	service *Service
	stacks  string
	web     string
	other   string
	victim  string
}

func newContainmentFixture(t *testing.T) *containmentFixture {
	t.Helper()
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	stacks := t.TempDir()
	web := filepath.Join(stacks, "web")
	other := filepath.Join(stacks, "other")
	for _, dir := range []string{filepath.Join(web, "data"), other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	victim := filepath.Join(other, "victim.txt")
	if err := os.WriteFile(victim, []byte(victimContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(web, "src.txt"), []byte("source"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &containmentFixture{
		service: NewService(&config.Config{StackLocation: stacks}, logger),
		stacks:  stacks,
		web:     web,
		other:   other,
		victim:  victim,
	}
}

func (f *containmentFixture) symlink(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, filepath.Join(f.web, name)); err != nil {
		t.Fatal(err)
	}
}

func (f *containmentFixture) requireVictimIntact(t *testing.T) {
	t.Helper()
	content, err := os.ReadFile(f.victim)
	if err != nil || string(content) != victimContent {
		t.Fatalf("victim changed: %q %v", content, err)
	}
	info, err := os.Stat(f.victim)
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("victim mode changed: %v %v", info, err)
	}
}

func (f *containmentFixture) requireOtherEntries(t *testing.T, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(f.other)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range entries {
		got = append(got, entry.Name())
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("other stack entries changed: %v, want %v", got, want)
	}
}

type containmentOperation struct {
	name string
	run  func(s *Service, path string) error
}

func mutatingOperations() []containmentOperation {
	uid := uint32(os.Getuid())
	return []containmentOperation{
		{"write", func(s *Service, path string) error {
			return s.WriteFile("web", WriteFileRequest{Path: path, Content: "overwritten"})
		}},
		{"upload", func(s *Service, path string) error {
			return s.WriteUploadedFile("web", UploadRequest{Path: path}, strings.NewReader("overwritten"), 11)
		}},
		{"mkdir", func(s *Service, path string) error {
			return s.CreateDirectory("web", CreateDirectoryRequest{Path: path})
		}},
		{"copy target", func(s *Service, path string) error {
			return s.Copy("web", CopyRequest{SourcePath: "src.txt", TargetPath: path})
		}},
		{"rename target", func(s *Service, path string) error {
			return s.Rename("web", RenameRequest{OldPath: "src.txt", NewPath: path})
		}},
		{"chmod", func(s *Service, path string) error {
			return s.Chmod("web", ChmodRequest{Path: path, Mode: "600"})
		}},
		{"chown", func(s *Service, path string) error {
			return s.Chown("web", ChownRequest{Path: path, OwnerID: &uid})
		}},
	}
}

func TestMutationsRefuseSymlinkToAnotherStack(t *testing.T) {
	for _, operation := range mutatingOperations() {
		t.Run(operation.name, func(t *testing.T) {
			fixture := newContainmentFixture(t)
			fixture.symlink(t, fixture.victim, "data/x")
			if err := operation.run(fixture.service, "data/x"); err == nil {
				t.Fatal("operation through a symlink out of the stack succeeded")
			}
			fixture.requireVictimIntact(t)
			fixture.requireOtherEntries(t, "victim.txt")
		})
	}
}

func TestSourceSymlinkToAnotherStackIsRefused(t *testing.T) {
	for _, test := range []struct {
		name string
		run  func(s *Service) error
	}{
		{"copy source", func(s *Service) error {
			return s.Copy("web", CopyRequest{SourcePath: "data/x", TargetPath: "copied"})
		}},
		{"read", func(s *Service) error {
			_, err := s.ReadFile("web", "data/x")
			return err
		}},
		{"download", func(s *Service) error {
			file, _, err := s.OpenFile("web", "data/x")
			if file != nil {
				_ = file.Close()
			}
			return err
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newContainmentFixture(t)
			fixture.symlink(t, fixture.victim, "data/x")
			if err := test.run(fixture.service); err == nil {
				t.Fatal("read through a symlink out of the stack succeeded")
			}
			if _, err := os.Lstat(filepath.Join(fixture.web, "copied")); !os.IsNotExist(err) {
				t.Fatalf("destination created: %v", err)
			}
		})
	}
}

func TestDeleteRemovesSymlinkAndNotItsTarget(t *testing.T) {
	fixture := newContainmentFixture(t)
	fixture.symlink(t, fixture.victim, "data/x")
	if err := fixture.service.Delete("web", DeleteRequest{Path: "data/x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(fixture.web, "data", "x")); !os.IsNotExist(err) {
		t.Fatalf("symlink not removed: %v", err)
	}
	fixture.requireVictimIntact(t)
}

func TestDeleteOfDirectorySymlinkKeepsTargetContents(t *testing.T) {
	fixture := newContainmentFixture(t)
	fixture.symlink(t, fixture.other, "data/x")
	if err := fixture.service.Delete("web", DeleteRequest{Path: "data/x"}); err != nil {
		t.Fatal(err)
	}
	fixture.requireVictimIntact(t)
}

func TestWriteIgnoresPlantedTemporarySymlink(t *testing.T) {
	for _, operation := range mutatingOperations()[:2] {
		t.Run(operation.name, func(t *testing.T) {
			fixture := newContainmentFixture(t)
			fixture.symlink(t, fixture.victim, "data/x.tmp")
			if err := operation.run(fixture.service, "data/x"); err != nil {
				t.Fatal(err)
			}
			fixture.requireVictimIntact(t)
			content, err := os.ReadFile(filepath.Join(fixture.web, "data", "x"))
			if err != nil || string(content) != "overwritten" {
				t.Fatalf("file not written: %q %v", content, err)
			}
			entries, err := os.ReadDir(filepath.Join(fixture.web, "data"))
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if entry.Name() != "x" && entry.Name() != "x.tmp" {
					t.Fatalf("temporary file left behind: %s", entry.Name())
				}
			}
		})
	}
}

func TestMutationsRefuseDanglingSymlinkIntoAnotherStack(t *testing.T) {
	for _, operation := range mutatingOperations() {
		t.Run(operation.name, func(t *testing.T) {
			fixture := newContainmentFixture(t)
			fixture.symlink(t, filepath.Join(fixture.other, "created.txt"), "data/x")
			if err := operation.run(fixture.service, "data/x"); err == nil {
				t.Fatal("operation through a dangling symlink out of the stack succeeded")
			}
			fixture.requireOtherEntries(t, "victim.txt")
		})
	}
}

func TestOperationsRefuseParentSymlinkToAnotherStack(t *testing.T) {
	uid := uint32(os.Getuid())
	operations := append(mutatingOperations(),
		containmentOperation{"copy source", func(s *Service, path string) error {
			return s.Copy("web", CopyRequest{SourcePath: path, TargetPath: "copied"})
		}},
		containmentOperation{"rename source", func(s *Service, path string) error {
			return s.Rename("web", RenameRequest{OldPath: path, NewPath: "moved"})
		}},
		containmentOperation{"delete", func(s *Service, path string) error {
			return s.Delete("web", DeleteRequest{Path: path})
		}},
		containmentOperation{"recursive chmod", func(s *Service, path string) error {
			return s.Chmod("web", ChmodRequest{Path: path, Mode: "600", Recursive: true})
		}},
		containmentOperation{"recursive chown", func(s *Service, path string) error {
			return s.Chown("web", ChownRequest{Path: path, OwnerID: &uid, Recursive: true})
		}},
		containmentOperation{"read", func(s *Service, path string) error {
			_, err := s.ReadFile("web", path)
			return err
		}},
		containmentOperation{"list", func(s *Service, path string) error {
			_, err := s.ListDirectory("web", filepath.Dir(path))
			return err
		}},
		containmentOperation{"stats", func(s *Service, path string) error {
			_, err := s.GetDirectoryStats("web", DirectoryStatsRequest{Path: filepath.Dir(path)})
			return err
		}},
		containmentOperation{"download", func(s *Service, path string) error {
			file, _, err := s.OpenFile("web", path)
			if file != nil {
				_ = file.Close()
			}
			return err
		}},
	)
	for _, operation := range operations {
		for _, name := range []string{"x", "victim.txt"} {
			t.Run(operation.name+" "+name, func(t *testing.T) {
				fixture := newContainmentFixture(t)
				fixture.symlink(t, fixture.other, "link")
				err := operation.run(fixture.service, "link/"+name)
				if err == nil {
					t.Fatal("operation through a parent symlink out of the stack succeeded")
				}
				if err.Error() != "path resolves outside stack directory" {
					t.Fatalf("unexpected error: %v", err)
				}
				fixture.requireVictimIntact(t)
				fixture.requireOtherEntries(t, "victim.txt")
			})
		}
	}
}

func TestRecursiveOperationsSkipSymlinksOutOfTheStack(t *testing.T) {
	fixture := newContainmentFixture(t)
	fixture.symlink(t, fixture.victim, "data/file-link")
	fixture.symlink(t, fixture.other, "data/dir-link")
	if err := os.WriteFile(filepath.Join(fixture.web, "data", "plain.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	uid := uint32(os.Getuid())

	if err := fixture.service.Chmod("web", ChmodRequest{Path: "data", Mode: "750", Recursive: true}); err != nil {
		t.Fatal(err)
	}
	if err := fixture.service.Chown("web", ChownRequest{Path: "data", OwnerID: &uid, Recursive: true}); err != nil {
		t.Fatal(err)
	}
	if err := fixture.service.Copy("web", CopyRequest{SourcePath: "data", TargetPath: "data-copy"}); err != nil {
		t.Fatal(err)
	}

	fixture.requireVictimIntact(t)
	info, err := os.Stat(filepath.Join(fixture.web, "data", "plain.txt"))
	if err != nil || info.Mode().Perm() != 0o750 {
		t.Fatalf("recursive chmod did not reach the plain file: %v %v", info, err)
	}
	for _, name := range []string{"file-link", "dir-link"} {
		if _, err := os.Lstat(filepath.Join(fixture.web, "data-copy", name)); !os.IsNotExist(err) {
			t.Fatalf("symlink %s was copied: %v", name, err)
		}
	}
}

func TestSymlinksInsideTheStackKeepWorking(t *testing.T) {
	fixture := newContainmentFixture(t)
	real := filepath.Join(fixture.web, "data", "real.txt")
	if err := os.WriteFile(real, []byte("real"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixture.symlink(t, "data", "dir-link")
	fixture.symlink(t, "data/real.txt", "file-link")
	fixture.symlink(t, filepath.Join(fixture.web, "data", "real.txt"), "absolute-link")

	content, err := fixture.service.ReadFile("web", "dir-link/real.txt")
	if err != nil || content.Content != "real" {
		t.Fatalf("read through directory symlink: %v %v", content, err)
	}
	content, err = fixture.service.ReadFile("web", "file-link")
	if err != nil || content.Content != "real" {
		t.Fatalf("read through file symlink: %v %v", content, err)
	}
	listing, err := fixture.service.ListDirectory("web", "dir-link")
	if err != nil || len(listing.Entries) != 1 || listing.Entries[0].Name != "real.txt" {
		t.Fatalf("list through directory symlink: %v %v", listing, err)
	}
	if _, err := fixture.service.GetDirectoryStats("web", DirectoryStatsRequest{Path: "dir-link"}); err != nil {
		t.Fatalf("stats through directory symlink: %v", err)
	}
	file, _, err := fixture.service.OpenFile("web", "file-link")
	if err != nil {
		t.Fatalf("download through file symlink: %v", err)
	}
	downloaded, err := io.ReadAll(file)
	_ = file.Close()
	if err != nil || !bytes.Equal(downloaded, []byte("real")) {
		t.Fatalf("download content: %q %v", downloaded, err)
	}

	if err := fixture.service.WriteFile("web", WriteFileRequest{Path: "dir-link/new.txt", Content: "new"}); err != nil {
		t.Fatalf("write through directory symlink: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(fixture.web, "data", "new.txt")); err != nil || string(got) != "new" {
		t.Fatalf("write landed elsewhere: %q %v", got, err)
	}
	if err := fixture.service.WriteFile("web", WriteFileRequest{Path: "file-link", Content: "updated"}); err != nil {
		t.Fatalf("write through file symlink: %v", err)
	}
	if err := fixture.service.WriteUploadedFile("web", UploadRequest{Path: "absolute-link"}, strings.NewReader("uploaded"), 8); err != nil {
		t.Fatalf("upload through absolute file symlink: %v", err)
	}
	if got, err := os.ReadFile(real); err != nil || string(got) != "uploaded" {
		t.Fatalf("write did not reach the link target: %q %v", got, err)
	}
	if info, err := os.Lstat(filepath.Join(fixture.web, "file-link")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink was replaced: %v %v", info, err)
	}

	if err := fixture.service.CreateDirectory("web", CreateDirectoryRequest{Path: "dir-link/sub"}); err != nil {
		t.Fatalf("mkdir through directory symlink: %v", err)
	}
	if err := fixture.service.Copy("web", CopyRequest{SourcePath: "file-link", TargetPath: "dir-link/copy.txt"}); err != nil {
		t.Fatalf("copy through symlinks: %v", err)
	}
	if err := fixture.service.Rename("web", RenameRequest{OldPath: "dir-link/copy.txt", NewPath: "dir-link/renamed.txt"}); err != nil {
		t.Fatalf("rename through symlink: %v", err)
	}
	if err := fixture.service.Chmod("web", ChmodRequest{Path: "file-link", Mode: "600"}); err != nil {
		t.Fatalf("chmod through file symlink: %v", err)
	}
	if info, err := os.Stat(real); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("chmod did not reach the link target: %v %v", info, err)
	}
	if err := fixture.service.Delete("web", DeleteRequest{Path: "dir-link/renamed.txt"}); err != nil {
		t.Fatalf("delete through symlink: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fixture.web, "data", "renamed.txt")); !os.IsNotExist(err) {
		t.Fatalf("file not deleted: %v", err)
	}
}
