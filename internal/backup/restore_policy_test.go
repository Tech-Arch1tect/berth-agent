package backup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/composepolicy"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
)

func TestRestoreRefusesComponentsOutsideWhatThePolicyAllows(t *testing.T) {
	base := t.TempDir()
	stacks, secrets := filepath.Join(base, "stacks"), filepath.Join(base, "secrets")
	for _, dir := range []string{filepath.Join(stacks, "app"), filepath.Join(stacks, "other"), secrets} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	policy, err := composepolicy.New(&config.Config{
		StackLocation:     stacks,
		SecretsLocation:   secrets,
		ComposeGrantsDir:  filepath.Join(base, "grants"),
		ComposeGrantTypes: "volumes,host_paths",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{policy: policy}

	allowed := []Component{
		{ID: "stack-directory", Kind: KindStackDirectory, SourcePath: filepath.Join(stacks, "app")},
		{ID: "secrets", Kind: KindSecrets, SourcePath: filepath.Join(secrets, "app")},
		{ID: "bind-mount:" + filepath.Join(stacks, "app", "data"), Kind: KindBindMount, SourcePath: filepath.Join(stacks, "app", "data")},
		{ID: "volume:app_data", Kind: KindVolume, VolumeName: "app_data", VolumeDef: &VolumeDefinition{Driver: "local"}},
		{ID: "anonymous-volume:web:/cache", Kind: KindAnonymousVolume, VolumeName: "4f1c"},
	}
	if err := service.checkRestorePolicy(t.Context(), "app", "app", allowed); err != nil {
		t.Fatalf("the stack's own components were refused: %v", err)
	}

	refused := map[string]Component{
		"another stack's directory": {ID: "stack-directory", Kind: KindStackDirectory, SourcePath: filepath.Join(stacks, "other")},
		"another stack's secrets":   {ID: "secrets", Kind: KindSecrets, SourcePath: filepath.Join(secrets, "other")},
		"a host path":               {ID: "bind-mount:/etc", Kind: KindBindMount, SourcePath: "/etc"},
		"another project's volume":  {ID: "volume:other_data", Kind: KindVolume, VolumeName: "other_data"},
		"a host path volume":        {ID: "volume:app_data", Kind: KindVolume, VolumeName: "app_data", VolumeDef: &VolumeDefinition{DriverOpts: map[string]string{"type": "none", "o": "bind", "device": "/srv/data"}}},
		"an unknown kind":           {ID: "mystery", Kind: ComponentKind("mystery")},
	}
	for name, component := range refused {
		if err := service.checkRestorePolicy(t.Context(), "app", "app", []Component{component}); !errors.Is(err, docker.ErrComposePolicy) {
			t.Errorf("%s: expected a policy refusal, got %v", name, err)
		}
	}

	if err := policy.SetGrants("app", composepolicy.Grants{
		Volumes:   []string{"other_data"},
		HostPaths: []composepolicy.HostPathGrant{{Path: "/etc"}, {Path: "/srv/data"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := service.checkRestorePolicy(t.Context(), "app", "app", []Component{refused["another project's volume"]}); err != nil {
		t.Errorf("the volume grant did not allow the restore: %v", err)
	}
	for _, name := range []string{"a host path", "a host path volume"} {
		err := service.checkRestorePolicy(t.Context(), "app", "app", []Component{refused[name]})
		if !errors.Is(err, docker.ErrComposePolicy) || !strings.Contains(err.Error(), "cannot be checked on the host") {
			t.Errorf("%s: a granted host path was restored without checking it on the host: %v", name, err)
		}
	}
}

func TestBackupSourcesUnderHostPathGrantsAreCheckedOnTheHost(t *testing.T) {
	base := t.TempDir()
	stacks, secrets := filepath.Join(base, "stacks"), filepath.Join(base, "secrets")
	if err := os.MkdirAll(filepath.Join(stacks, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	policy, err := composepolicy.New(&config.Config{
		StackLocation:     stacks,
		SecretsLocation:   secrets,
		ComposeGrantsDir:  filepath.Join(base, "grants"),
		ComposeGrantTypes: "host_paths",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := policy.SetGrants("app", composepolicy.Grants{HostPaths: []composepolicy.HostPathGrant{{Path: "/srv/media", ReadOnly: true}}}); err != nil {
		t.Fatal(err)
	}
	service := &Service{policy: policy}

	inside := []Component{{ID: "bind-mount:data", Kind: KindBindMount, SourcePath: filepath.Join(stacks, "app", "data")}}
	if err := service.verifySourcesOnHost(t.Context(), "app", inside); err != nil {
		t.Fatalf("a source inside the stack needed the host check: %v", err)
	}
	granted := []Component{{ID: "bind-mount:/srv/media", Kind: KindBindMount, SourcePath: "/srv/media"}}
	if err := service.verifySourcesOnHost(t.Context(), "app", granted); !errors.Is(err, docker.ErrComposePolicy) {
		t.Fatalf("a granted host source was backed up without checking it on the host: %v", err)
	}
}

func TestRestoreDoesNotRestartAStackThePolicyRefuses(t *testing.T) {
	base := t.TempDir()
	stacks := filepath.Join(base, "stacks")
	stackPath := filepath.Join(stacks, "app")
	if err := os.MkdirAll(stackPath, 0o755); err != nil {
		t.Fatal(err)
	}
	policy, err := composepolicy.New(&config.Config{StackLocation: stacks, SecretsLocation: filepath.Join(base, "secrets"), ComposeGrantsDir: filepath.Join(base, "grants"), ComposeGrantTypes: "none"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{policy: policy}
	write := func(compose string) {
		if err := os.WriteFile(filepath.Join(stackPath, "compose.yaml"), []byte(compose), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("services:\n  web:\n    image: busybox\n    volumes: [\"./data:/data\"]\n")
	if err := service.checkBeforeRestart(t.Context(), "app", stackPath, "app"); err != nil {
		t.Fatalf("an allowed stack was not restarted: %v", err)
	}
	write("services:\n  web:\n    image: busybox\n    volumes: [\"./:/app\", \"./data:/data\"]\n")
	if err := service.checkBeforeRestart(t.Context(), "app", stackPath, "app"); !errors.Is(err, docker.ErrComposePolicy) {
		t.Fatalf("a refused stack would be restarted: %v", err)
	}
}
