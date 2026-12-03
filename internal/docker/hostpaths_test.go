package docker

import (
	"slices"
	"testing"
)

func TestHostPathProbeRefusesPathsThatCouldForgeItsOutput(t *testing.T) {
	var client *Client
	for _, path := range []string{"/srv/a\nBERTH_NODE\n/srv/b", "/srv/a\rb"} {
		if _, err := client.ProbeHostPaths(t.Context(), "image", nil, []string{path}); err == nil {
			t.Errorf("%q was sent to the host probe", path)
		}
	}
}

func TestParseHostPaths(t *testing.T) {
	output := "noise\nBERTH_NODE\n/srv/a\ndir\n/data/a\n 64769:12 64769:5 64769:2\nBERTH_NODE\n/srv/b\nmissing\n\n\n"
	probes := parseHostPaths(output)
	a, b := probes["/srv/a"], probes["/srv/b"]
	if len(probes) != 2 || a.Type != "dir" || a.Resolved != "/data/a" || !slices.Equal(a.Identities, []string{"64769:12", "64769:5", "64769:2"}) {
		t.Fatalf("parsed %+v", probes)
	}
	if b.Type != "missing" || b.Resolved != "" || len(b.Identities) != 0 {
		t.Fatalf("parsed %+v", b)
	}
}

func TestHostPathsOverlapWhenOneDirectoryContainsTheOther(t *testing.T) {
	stack := HostPath{Identities: []string{"1:30", "1:20", "1:2"}}
	backupInsideStack := HostPath{Identities: []string{"1:40", "1:30", "1:20", "1:2"}}
	sameDirectoryThroughABindMount := HostPath{Identities: []string{"1:30", "9:7", "9:2"}}
	sibling := HostPath{Identities: []string{"1:31", "1:20", "1:2"}}
	unknown := HostPath{}

	for name, test := range map[string]struct {
		a, b HostPath
		want bool
	}{
		"backup inside the source":         {stack, backupInsideStack, true},
		"source inside the backup":         {backupInsideStack, stack, true},
		"same directory at another path":   {stack, sameDirectoryThroughABindMount, true},
		"siblings":                         {stack, sibling, false},
		"no identity known for either one": {stack, unknown, false},
	} {
		if got := test.a.Overlaps(test.b); got != test.want {
			t.Errorf("%s: got %v, want %v", name, got, test.want)
		}
	}
}
