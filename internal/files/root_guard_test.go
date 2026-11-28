package files

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

func rootGuardService(t *testing.T) (*Service, string) {
	t.Helper()
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	stacks := t.TempDir()
	stack := filepath.Join(stacks, "web")
	if err := os.MkdirAll(filepath.Join(stack, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"docker-compose.yml", "data/keep.txt"} {
		if err := os.WriteFile(filepath.Join(stack, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(".", filepath.Join(stack, "self")); err != nil {
		t.Fatal(err)
	}
	return NewService(&config.Config{StackLocation: stacks}, logger), stack
}

var stackRootSpellings = []string{"/", ".", "./", "data/..", "self"}

func requireStackIntact(t *testing.T, stack string) {
	t.Helper()
	for _, name := range []string{"docker-compose.yml", "data/keep.txt"} {
		if _, err := os.Stat(filepath.Join(stack, name)); err != nil {
			t.Fatalf("%s lost: %v", name, err)
		}
	}
}

func TestStackRootCannotBeDeletedMovedOrCopied(t *testing.T) {
	for _, root := range stackRootSpellings {
		for _, test := range []struct {
			name string
			run  func(s *Service) error
		}{
			{"delete", func(s *Service) error { return s.Delete("web", DeleteRequest{Path: root}) }},
			{"rename source", func(s *Service) error { return s.Rename("web", RenameRequest{OldPath: root, NewPath: "moved"}) }},
			{"copy source", func(s *Service) error { return s.Copy("web", CopyRequest{SourcePath: root, TargetPath: "copied"}) }},
			{"recursive chmod", func(s *Service) error {
				return s.Chmod("web", ChmodRequest{Path: root, Mode: "700", Recursive: true})
			}},
			{"recursive chown", func(s *Service) error {
				owner := uint32(os.Getuid())
				return s.Chown("web", ChownRequest{Path: root, OwnerID: &owner, Recursive: true})
			}},
		} {
			t.Run(test.name+" "+root, func(t *testing.T) {
				service, stack := rootGuardService(t)
				err := test.run(service)
				if !errors.Is(err, ErrStackRootPath) {
					t.Fatalf("not refused: %v", err)
				}
				requireStackIntact(t, stack)
				if test.name == "recursive chmod" {
					info, statErr := os.Stat(filepath.Join(stack, "data"))
					if statErr != nil || info.Mode().Perm() != 0o755 {
						t.Fatalf("modes changed: %v %v", info.Mode(), statErr)
					}
				}
			})
		}
	}
}

func TestStackRootStillAllowsSafeOperations(t *testing.T) {
	service, stack := rootGuardService(t)
	if err := service.Chmod("web", ChmodRequest{Path: "/", Mode: "750"}); err != nil {
		t.Fatalf("chmod of the root itself refused: %v", err)
	}
	if err := service.Delete("web", DeleteRequest{Path: "data"}); err != nil {
		t.Fatalf("nested delete refused: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stack, "data")); !os.IsNotExist(err) {
		t.Fatalf("nested directory not deleted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stack, "docker-compose.yml")); err != nil {
		t.Fatalf("compose file lost: %v", err)
	}
}
