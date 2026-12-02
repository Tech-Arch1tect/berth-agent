package images

import "testing"

func TestUpdateChecksUseTheCredentialScopedToTheStackAndImage(t *testing.T) {
	credentials := []RegistryCredential{
		{Registry: "ghcr.io", Username: "prod-acme", StackPattern: "prod-*", ImagePattern: "ghcr.io/acme/*"},
		{Registry: "ghcr.io", Username: "any-stack-wide", StackPattern: "*"},
	}
	for _, test := range []struct {
		stack, image, user string
	}{
		{"prod-web", "ghcr.io/acme/web:1", "prod-acme"},
		{"prod-web", "ghcr.io/public/x:1", "any-stack-wide"},
		{"dev-web", "ghcr.io/acme/web:1", "any-stack-wide"},
		{"dev-web", "mysql:8", ""},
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
