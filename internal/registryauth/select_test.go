package registryauth

import "testing"

func TestEachImageGetsOnlyTheCredentialScopedToIt(t *testing.T) {
	credentials := []Credential{
		{Registry: "ghcr.io", Username: "acme-bot", ImagePattern: "ghcr.io/acme/*"},
		{Registry: "ghcr.io", Username: "acme-web-bot", ImagePattern: "ghcr.io/acme/web*"},
		{Registry: "ghcr.io", Username: "other-bot", ImagePattern: "ghcr.io/other/*"},
		{Registry: "registry.example.com:5000", Username: "any-image"},
		{Registry: "https://index.docker.io/", Username: "hub-user", ImagePattern: "myorg/*"},
	}
	for _, test := range []struct {
		image string
		user  string
	}{
		{"mysql:8", ""},
		{"docker.io/library/redis:7", ""},
		{"myorg/app:1", "hub-user"},
		{"ghcr.io/acme/api:1", "acme-bot"},
		{"ghcr.io/acme/web:2", "acme-web-bot"},
		{"ghcr.io/other/tool@sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "other-bot"},
		{"ghcr.io/public/thing:latest", ""},
		{"ghcr.io/acme/team/nested:1", ""},
		{"registry.example.com:5000/anything/at/all:3", "any-image"},
		{"registry.example.com/anything:3", ""},
	} {
		got := Select(test.image, credentials)
		user := ""
		if got != nil {
			user = got.Username
		}
		if user != test.user {
			t.Errorf("%s: got credential %q, want %q", test.image, user, test.user)
		}
	}
}

func TestARegistryWideCredentialIsTheFallbackAndTheOnlyOneForBuilds(t *testing.T) {
	credentials := []Credential{
		{Registry: "ghcr.io", Username: "wide"},
		{Registry: "ghcr.io", Username: "scoped", ImagePattern: "ghcr.io/acme/*"},
	}
	if got := Select("ghcr.io/acme/api:1", credentials); got == nil || got.Username != "scoped" {
		t.Fatalf("scoped image: %+v", got)
	}
	if got := Select("ghcr.io/public/x:1", credentials); got == nil || got.Username != "wide" {
		t.Fatalf("other image: %+v", got)
	}
	wide := RegistryWide(credentials)
	if len(wide) != 1 || wide[0].Username != "wide" {
		t.Fatalf("build credentials: %+v", wide)
	}
}
