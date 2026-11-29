package composeeditor

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

const formattedCompose = `# stack for the site
services:
  web:
    image: nginx:2

  # the database
  db:
    image: postgres

volumes:
  data: {}

# shared network
networks:
  front: {}
`

func TestComposeEditsWriteOneConsistentLayout(t *testing.T) {
	for name, original := range map[string]string{
		"compact": "# stack for the site\nservices:\n  web:\n    image: nginx:1\n  # the database\n  db:\n    image: postgres\nvolumes:\n  data: {}\n# shared network\nnetworks:\n  front: {}\n",
		"spaced":  "# stack for the site\nservices:\n\n  web:\n    image: nginx:1\n\n  # the database\n  db:\n    image: postgres\n\nvolumes:\n  data: {}\n\n# shared network\nnetworks:\n  front: {}\n",
		"written": formattedCompose,
	} {
		t.Run(name, func(t *testing.T) {
			logger, err := logging.NewLogger("error")
			if err != nil {
				t.Fatal(err)
			}
			stacks := t.TempDir()
			if err := os.MkdirAll(filepath.Join(stacks, "web"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stacks, "web", "docker-compose.yml"), []byte(original), 0o644); err != nil {
				t.Fatal(err)
			}
			image := "nginx:2"
			_, modified, err := NewService(&config.Config{StackLocation: stacks}, logger).PreviewCompose(context.Background(), "web", ComposeChanges{ServiceChanges: map[string]ServiceChanges{"web": {Image: &image}}})
			if err != nil {
				t.Fatal(err)
			}
			if modified != formattedCompose {
				t.Fatalf("modified compose:\n%s\nwant:\n%s", modified, formattedCompose)
			}
		})
	}
}
