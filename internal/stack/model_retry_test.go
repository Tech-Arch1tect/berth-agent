package stack

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
	"github.com/tech-arch1tect/berth-agent/internal/stackstate"
)

type switchablePolicy struct {
	mu      sync.Mutex
	refusal error
	checks  int
}

func (p *switchablePolicy) CheckCompose(context.Context, string, string, docker.ComposeFiles, bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.checks++
	return p.refusal
}

func (p *switchablePolicy) set(refusal error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refusal = refusal
}

func (p *switchablePolicy) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.checks
}

func newModelCache(t *testing.T, policy docker.ComposePolicy, services string) (*ComposeModelCache, string) {
	t.Helper()
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	stacks := t.TempDir()
	if err := os.MkdirAll(filepath.Join(stacks, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stacks, "app", "docker-compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	servicesFile := filepath.Join(bin, "services")
	if err := os.WriteFile(servicesFile, []byte(services), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '{\"name\":\"app\",\"services\":%s}' \"$(cat " + servicesFile + ")\"\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	return NewComposeModelCache(stacks, docker.NewCommandExecutor(stacks, policy), logger), servicesFile
}

func TestAStackRefusedAtFirstLoadRecoversWithoutAFileChange(t *testing.T) {
	policy := &switchablePolicy{refusal: errors.New(`service web: volumes "/etc/hostname" needs the host_paths grant`)}
	cache, _ := newModelCache(t, policy, `{"web":{}}`)

	if err := cache.loadAllStackModels(); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.Model("app"); err == nil || !strings.Contains(err.Error(), "needs the host_paths grant") {
		t.Fatalf("a refused stack reported %v", err)
	}
	checks := policy.count()
	if _, err := cache.Model("app"); err == nil {
		t.Fatal("a refused stack loaded without a change")
	}
	if policy.count() != checks {
		t.Fatalf("a refused stack was reloaded within %v", modelRetryInterval)
	}

	policy.set(nil)
	cache.mu.Lock()
	cache.attempts["app"] = time.Now().Add(-modelRetryInterval)
	cache.mu.Unlock()

	model, err := cache.Model("app")
	if err != nil || len(model.DefaultServices) != 1 || model.DefaultServices[0] != "web" {
		t.Fatalf("after the grant the stack has %+v, %v", model, err)
	}
}

func TestAnEnvChangeReloadsTheStack(t *testing.T) {
	cache, services := newModelCache(t, &switchablePolicy{}, `{"web":{}}`)
	if err := cache.loadAllStackModels(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(services, []byte(`{"web":{},"worker":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	cache.handleFileEvent(fsnotify.Event{Name: filepath.Join(cache.stackLocation, "app", ".env"), Op: fsnotify.Write})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if model, _ := cache.Model("app"); len(model.DefaultServices) == 2 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	model, _ := cache.Model("app")
	t.Fatalf("services after an .env change: %v", model.DefaultServices)
}

func TestHealthNamesWhyTheServiceListIsMissing(t *testing.T) {
	refusal := errors.New(`the compose policy refuses this stack: service web: volumes "/etc/hostname" needs the host_paths grant`)
	state := stackstate.Evaluate(nil, refusal, []stackstate.ContainerFacts{{Service: "web", State: "running"}})
	want := `compose file refused or unreadable: the compose policy refuses this stack: service web: volumes "/etc/hostname" needs the host_paths grant`
	if state.Healthy || len(state.Reasons) == 0 || state.Reasons[0] != want {
		t.Fatalf("reasons %q", state.Reasons)
	}
}
