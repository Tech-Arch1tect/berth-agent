package operations

import (
	"errors"
	"testing"

	"github.com/tech-arch1tect/berth-agent/internal/registryauth"
)

func TestRegistryCredentialsMustNameAHostAndAPlainUser(t *testing.T) {
	for _, test := range []struct {
		registry string
		username string
		valid    bool
	}{
		{"ghcr.io", "ci-bot", true},
		{"registry.example.com:5000", "deploy", true},
		{"docker.io", "user", true},
		{"--config=/tmp/x", "user", false},
		{"-H", "user", false},
		{"https://ghcr.io", "user", false},
		{"ghcr.io/org", "user", false},
		{"ghcr.io", "--password=x", false},
		{"ghcr.io", "", false},
		{"ghcr.io", "user\nother", false},
	} {
		err := validateRegistryCredential(registryauth.Credential{Registry: test.registry, Username: test.username})
		if (err == nil) != test.valid || (err != nil && !errors.Is(err, ErrInvalidRegistry)) {
			t.Errorf("registry %q user %q: got %v, want valid=%v", test.registry, test.username, err, test.valid)
		}
	}
}
