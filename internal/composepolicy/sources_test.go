package composepolicy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
)

func hasReason(violations []Violation, key, reasonPart string) bool {
	for _, violation := range violations {
		if violation.Key == key && strings.Contains(violation.Reason, reasonPart) {
			return true
		}
	}
	return false
}

func TestPathsBeneathAWritableBindAreRefused(t *testing.T) {
	refused := map[string]struct {
		files map[string]string
		key   string
	}{
		"bind beneath a writable bind": {
			files: map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n    volumes: [\"./:/app\", \"./data:/data:ro\"]\n"},
			key:   "volumes",
		},
		"compose file beneath a writable bind": {
			files: map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n    volumes: [\"./:/app\"]\n"},
			key:   "compose file",
		},
		"bind beneath another service's writable bind": {
			files: map[string]string{"compose.yaml": "services:\n  a:\n    image: busybox\n    volumes: [\"./shared:/x\"]\n  b:\n    image: busybox\n    volumes: [\"./shared/sub:/y:ro\"]\n"},
			key:   "volumes",
		},
		"env file beneath a writable bind": {
			files: map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n    volumes: [\"./conf:/conf\"]\n    env_file: [./conf/app.env]\n", "conf/app.env": "A=1\n"},
			key:   "env_file",
		},
		"secret file beneath a writable bind": {
			files: map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n    volumes: [\"./conf:/conf\"]\n    secrets: [s]\nsecrets:\n  s:\n    file: ./conf/s\n", "conf/s": "x"},
			key:   "secrets.s.file",
		},
		"included file beneath a writable bind": {
			files: map[string]string{"compose.yaml": "include: [sub/inc.yaml]\nservices:\n  web:\n    image: busybox\n    volumes: [\"./sub:/sub\"]\n", "sub/inc.yaml": "services: {}\n"},
			key:   "compose file",
		},
	}
	for name, test := range refused {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, everyGrantType)
			f.writeStack(t, "app", test.files)
			if !hasReason(violationsOf(t, f.check(t, "app")), test.key, "beneath the writable bind") {
				t.Fatalf("expected %q beneath a writable bind to be refused, got %v", test.key, f.check(t, "app"))
			}
		})
	}

	allowed := map[string]string{
		"read-only parent":     "services:\n  web:\n    image: busybox\n    volumes: [\"./:/app:ro\", \"./data:/data\"]\n",
		"siblings":             "services:\n  web:\n    image: busybox\n    volumes: [\"./src:/app\", \"./data:/data\"]\n",
		"same directory twice": "services:\n  a:\n    image: busybox\n    volumes: [\"./data:/x\"]\n  b:\n    image: busybox\n    volumes: [\"./data:/y\"]\n",
	}
	for name, compose := range allowed {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, everyGrantType)
			f.writeStack(t, "app", map[string]string{"compose.yaml": compose})
			if err := f.check(t, "app"); err != nil {
				t.Fatalf("refused: %v", err)
			}
		})
	}
}

func TestHostPathGrantsOfDifferentStacksMayNotOverlap(t *testing.T) {
	f := newFixture(t, everyGrantType)
	if err := f.policy.SetGrants("media", Grants{HostPaths: []HostPathGrant{{Path: "/srv/media", ReadOnly: true}}}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/srv", "/srv/media", "/srv/media/films"} {
		err := f.policy.SetGrants("app", Grants{HostPaths: []HostPathGrant{{Path: path}}})
		if !errors.Is(err, ErrInvalidGrants) || !strings.Contains(err.Error(), `"media"`) {
			t.Errorf("%s: expected an overlap with stack media, got %v", path, err)
		}
	}
	if err := f.policy.SetGrants("app", Grants{HostPaths: []HostPathGrant{{Path: "/srv/backup-src"}}}); err != nil {
		t.Fatalf("a separate host path was refused: %v", err)
	}

	if err := os.WriteFile(filepath.Join(f.grants, "app.json"), []byte(`{"host_paths":[{"path":"/srv"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f.writeStack(t, "app", map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n"})
	if !hasReason(violationsOf(t, f.check(t, "app")), "host_paths grant", `overlaps stack "media"`) {
		t.Fatal("an overlapping grant written outside the API was not refused at check time")
	}
}

func TestUnreadableGrantsOfAnotherStackRefuseHostPathGrants(t *testing.T) {
	f := newFixture(t, everyGrantType)
	f.writeStack(t, "app", map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n"})
	if err := f.policy.SetGrants("app", Grants{HostPaths: []HostPathGrant{{Path: "/srv/app"}}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.grants, "other.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.check(t, "app"); !errors.Is(err, docker.ErrComposePolicy) {
		t.Fatalf("expected a refusal while another stack's grants cannot be read, got %v", err)
	}

	f.writeStack(t, "plain", map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n"})
	if err := f.check(t, "plain"); err != nil {
		t.Fatalf("a stack without host path grants was refused: %v", err)
	}
}

func startCheck(t *testing.T, f *fixture, stack string) error {
	t.Helper()
	files, err := docker.FindComposeFiles(filepath.Join(f.stacks, stack))
	if err != nil {
		t.Fatal(err)
	}
	return f.policy.CheckCompose(t.Context(), stack, loader.NormalizeProjectName(stack), files, true)
}

func TestGrantedSourcesAreResolvedOnTheHostBeforeContainersStart(t *testing.T) {
	newGrantedStack := func(t *testing.T, resolved map[string]string) (*fixture, *[][]string) {
		f := newFixture(t, everyGrantType)
		f.writeStack(t, "app", map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n    volumes: [\"/srv/media/films:/films\", \"/var/run/docker.sock:/var/run/docker.sock\"]\n"})
		if err := f.policy.SetGrants("app", Grants{HostPaths: []HostPathGrant{{Path: "/srv/media"}}, DockerSocket: true}); err != nil {
			t.Fatal(err)
		}
		var calls [][]string
		f.policy.resolveOnHost = func(_ context.Context, paths []string) (map[string]string, error) {
			calls = append(calls, paths)
			return resolved, nil
		}
		return f, &calls
	}

	f, calls := newGrantedStack(t, map[string]string{
		"/srv/media/films":     "/data/media/films",
		"/srv/media":           "/data/media",
		"/var/run/docker.sock": "/run/docker.sock",
	})
	if err := f.check(t, "app"); err != nil || len(*calls) != 0 {
		t.Fatalf("a read-only command checked the host or was refused: %v, %d calls", err, len(*calls))
	}
	if err := startCheck(t, f, "app"); err != nil {
		t.Fatalf("sources that resolve inside their grants were refused: %v", err)
	}

	f, _ = newGrantedStack(t, map[string]string{
		"/srv/media/films":     "/",
		"/srv/media":           "/srv/media",
		"/var/run/docker.sock": "/var/run/docker.sock",
	})
	if !hasReason(violationsOf(t, startCheck(t, f, "app")), "volumes", "resolves to") {
		t.Fatal("a source that resolves outside its grant on the host was allowed")
	}

	f, _ = newGrantedStack(t, map[string]string{"/srv/media": "/srv/media", "/var/run/docker.sock": "/var/run/docker.sock"})
	if !hasReason(violationsOf(t, startCheck(t, f, "app")), "volumes", "cannot be resolved") {
		t.Fatal("a source that could not be resolved on the host was allowed")
	}

	f, _ = newGrantedStack(t, nil)
	f.policy.resolveOnHost = func(context.Context, []string) (map[string]string, error) {
		return nil, errors.New("helper failed")
	}
	if err := startCheck(t, f, "app"); !errors.Is(err, docker.ErrComposePolicy) {
		t.Fatalf("a failed host check allowed the start: %v", err)
	}

	f, _ = newGrantedStack(t, nil)
	f.policy.resolveOnHost = nil
	if err := startCheck(t, f, "app"); !errors.Is(err, docker.ErrComposePolicy) {
		t.Fatalf("a start without a host resolver was allowed: %v", err)
	}
}
