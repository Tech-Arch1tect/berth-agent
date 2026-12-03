package registryauth

import (
	"slices"
	"testing"
)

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
		{"ghcr.io/acme/team/nested:1", "acme-bot"},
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

func TestBuildsLogInOnlyTheFirstRegistryWideCredentialOfEachRegistry(t *testing.T) {
	credentials := []Credential{
		{Registry: "ghcr.io", Username: "exact-stack"},
		{Registry: "https://GHCR.io/", Username: "any-stack"},
		{Registry: "registry.example.com", Username: "example"},
	}
	wide := RegistryWide(credentials)
	if len(wide) != 2 || wide[0].Username != "exact-stack" || wide[1].Username != "example" {
		t.Fatalf("build credentials: %+v", wide)
	}
}

func TestSelectionEdgeCases(t *testing.T) {
	credentials := []Credential{
		{Registry: "docker.io", Username: "official", ImagePattern: "redis"},
		{Registry: "registry-1.docker.io", Username: "hub-library", ImagePattern: "docker.io/library/*"},
		{Registry: "HTTPS://Registry.Example.com:5000/", Username: "first-tie", ImagePattern: "registry.example.com:5000/a*"},
		{Registry: "registry.example.com:5000", Username: "second-tie", ImagePattern: "registry.example.com:5000/*b"},
	}
	for _, test := range []struct {
		image string
		user  string
	}{
		{"redis:7", "hub-library"},
		{"docker.io/library/mysql", "hub-library"},
		{"index.docker.io/library/mysql:8", "hub-library"},
		{"registry.example.com:5000/ab:1", "first-tie"},
		{"registry.example.com:5000/xb:1", "second-tie"},
		{"UPPER/case:1", ""},
		{"", ""},
	} {
		got := Select(test.image, credentials)
		user := ""
		if got != nil {
			user = got.Username
		}
		if user != test.user {
			t.Errorf("%q: got credential %q, want %q", test.image, user, test.user)
		}
	}
}

func TestTheStacksOwnCredentialComesBeforePatternsAndPatternsBeforeEveryStack(t *testing.T) {
	ordered := OrderForStack("prod-web", []Credential{
		{Username: "every-stack", StackPattern: "*"},
		{Username: "prod-first", StackPattern: "prod-*"},
		{Username: "own", StackPattern: "prod-web"},
		{Username: "prod-second", StackPattern: "*-web"},
	})
	var users []string
	for _, credential := range ordered {
		users = append(users, credential.Username)
	}
	if want := []string{"own", "prod-first", "prod-second", "every-stack"}; !slices.Equal(users, want) {
		t.Fatalf("order %v, want %v", users, want)
	}
}

func TestPatternsFollowBerthsStackPatternRules(t *testing.T) {
	for _, test := range []struct {
		pattern, text string
		matches       bool
	}{
		{"*", "anything/at/all", true},
		{"ghcr.io/acme/*", "ghcr.io/acme/team/web", true},
		{"GHCR.io/Acme/*", "ghcr.io/acme/web", true},
		{"ghcr.io/*/web", "ghcr.io/acme/team/web", true},
		{"ghcr.io/*/web", "ghcr.io/acme/api", false},
		{"ghcr.io/*/web", "ghcr.io/acme/web/extra", false},
		{"a*b*b", "ab", false},
		{"a*b*b", "abb", true},
		{"prod-*-web", "prod-web", false},
		{"prod-*-web", "prod-eu-web", true},
		{"a*a", "a", false},
		{"acme?", "acme1", false},
		{"[a]cme", "acme", false},
		{"exact", "EXACT", true},
		{"exact", "exact-not", false},
		{"", "", true},
		{"", "web", false},
	} {
		if got := PatternMatches(test.pattern, test.text); got != test.matches {
			t.Errorf("PatternMatches(%q, %q) = %v, want %v", test.pattern, test.text, got, test.matches)
		}
	}
}
