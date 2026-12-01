package docker

import (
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
	output := "noise\nBERTH_NODE\n/srv/a\ndir\n/data/a\nBERTH_NODE\n/srv/b\nmissing\n\n"
	probes := parseHostPaths(output)
	if probes["/srv/a"] != (HostPath{Type: "dir", Resolved: "/data/a"}) || probes["/srv/b"] != (HostPath{Type: "missing"}) || len(probes) != 2 {
		t.Fatalf("parsed %+v", probes)
	}
}
