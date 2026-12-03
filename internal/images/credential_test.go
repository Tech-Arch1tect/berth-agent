package images

import (
	"testing"

	"github.com/tech-arch1tect/berth-agent/internal/registryauth"
)

func TestUpdateChecksUseTheCredentialScopedToTheStackAndImage(t *testing.T) {
	credentials := []registryauth.Credential{
		{Registry: "ghcr.io", Username: "prod-acme", StackPattern: "prod-*", ImagePattern: "ghcr.io/acme/*"},
		{Registry: "ghcr.io", Username: "any-stack-wide", StackPattern: "*"},
		{Registry: "ghcr.io", Username: "staging-acme", StackPattern: "Staging-*", ImagePattern: "ghcr.io/acme/*"},
	}
	for _, test := range []struct {
		stack, image, user string
	}{
		{"prod-web", "ghcr.io/acme/web:1", "prod-acme"},
		{"prod-web", "ghcr.io/public/x:1", "any-stack-wide"},
		{"dev-web", "ghcr.io/acme/web:1", "any-stack-wide"},
		{"dev-web", "mysql:8", ""},
		{"staging-web", "ghcr.io/acme/team/web:1", "staging-acme"},
	} {
		got := credentialFor(test.stack, test.image, credentials)
		user := ""
		if got != nil {
			user = got.Username
		}
		if user != test.user {
			t.Errorf("%s %s: got %q, want %q", test.stack, test.image, user, test.user)
		}
	}
}

func TestUpdateChecksPreferTheMostSpecificStackPattern(t *testing.T) {
	credentials := []registryauth.Credential{
		{Registry: "ghcr.io", Username: "any-stack", StackPattern: "*"},
		{Registry: "ghcr.io", Username: "prod-stacks", StackPattern: "prod-*"},
		{Registry: "ghcr.io", Username: "this-stack", StackPattern: "prod-web"},
	}
	for stack, want := range map[string]string{"prod-web": "this-stack", "prod-api": "prod-stacks", "dev": "any-stack"} {
		if got := credentialFor(stack, "ghcr.io/acme/web:1", credentials); got == nil || got.Username != want {
			t.Errorf("%s: got %+v, want %s", stack, got, want)
		}
	}
}
