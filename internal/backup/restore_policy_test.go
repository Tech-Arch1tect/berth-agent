package backup

import (
	"errors"
	"os"
	"path/filepath"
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
	})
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
	if err := service.checkRestorePolicy("app", "app", allowed); err != nil {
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
		if err := service.checkRestorePolicy("app", "app", []Component{component}); !errors.Is(err, docker.ErrComposePolicy) {
			t.Errorf("%s: expected a policy refusal, got %v", name, err)
		}
	}

	if err := policy.SetGrants("app", composepolicy.Grants{
		Volumes:   []string{"other_data"},
		HostPaths: []composepolicy.HostPathGrant{{Path: "/etc"}, {Path: "/srv/data"}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a host path", "another project's volume", "a host path volume"} {
		if err := service.checkRestorePolicy("app", "app", []Component{refused[name]}); err != nil {
			t.Errorf("%s: the grant did not allow the restore: %v", name, err)
		}
	}
}
