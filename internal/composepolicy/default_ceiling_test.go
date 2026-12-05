package composepolicy

import (
	"slices"
	"testing"

	"github.com/tech-arch1tect/berth-agent/config"
)

func TestEveryGrantTypeIsAllowedWhenTheCeilingIsUnset(t *testing.T) {
	t.Setenv("COMPOSE_GRANT_TYPES", "")
	f := newFixture(t, config.NewConfig().ComposeGrantTypes)

	grants := Grants{
		Networks:       []string{"proxy"},
		Volumes:        []string{"shared_data"},
		ContainerNames: []string{"proxy"},
		ExternalLinks:  []string{"database"},
		Capabilities:   []string{"NET_ADMIN"},
		Devices:        []string{"/dev/fuse"},
		HostPaths:      []HostPathGrant{{Path: "/srv/media", ReadOnly: true}},
		HostNamespaces: []string{NamespacePID},
		DockerSocket:   true,
		Privileged:     true,
		Build:          []string{BuildSSH},
	}
	if !slices.Equal(grants.kindsInUse(), grantKinds) {
		t.Fatalf("the grant document covers %v, not every grant type %v", grants.kindsInUse(), grantKinds)
	}
	if err := f.policy.SetGrants("app", grants); err != nil {
		t.Fatalf("a grant type was refused with the default ceiling: %v", err)
	}
}
