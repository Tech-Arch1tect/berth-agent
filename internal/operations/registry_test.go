package operations

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tech-arch1tect/berth-agent/internal/registryauth"
)

func TestLoginUsesTheRegistryHostWhateverFormItWasSavedIn(t *testing.T) {
	binDir := t.TempDir()
	logins := filepath.Join(binDir, "logins")
	fakeDocker := "#!/bin/sh\necho \"$@\" >> " + logins + "\nexit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "docker"), []byte(fakeDocker), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":/usr/bin:/bin")
	service := &Service{}

	configDir, err := service.createTempDockerConfigWithBroadcast(t.Context(), []registryauth.Credential{
		{Registry: "HTTPS://GHCR.io/", Username: "ci-bot"},
		{Registry: "http://registry.example.com:5000", Username: "deploy"},
	}, NewBroadcaster())
	if err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(configDir)
	recorded, err := os.ReadFile(logins)
	if err != nil {
		t.Fatal(err)
	}
	want := "login --username=ci-bot --password-stdin ghcr.io\nlogin --username=deploy --password-stdin registry.example.com:5000\n"
	if string(recorded) != want {
		t.Fatalf("docker was asked for\n%s\nwant\n%s", recorded, want)
	}

	if _, err := service.createTempDockerConfigWithBroadcast(t.Context(), []registryauth.Credential{{Registry: "https://ghcr.io/org", Username: "ci-bot"}}, NewBroadcaster()); !errors.Is(err, ErrInvalidRegistry) {
		t.Fatalf("a registry with a path was accepted: %v", err)
	}
	if recorded, _ := os.ReadFile(logins); strings.Contains(string(recorded), "org") {
		t.Fatalf("docker login ran for a registry with a path: %s", recorded)
	}
}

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
