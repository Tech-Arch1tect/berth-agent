package stack

import (
	"testing"

	"github.com/docker/docker/api/types/volume"
)

func TestMergeVolumeInformationListsEachVolumeOnce(t *testing.T) {
	usedBy := func(container string) []VolumeUsage {
		return []VolumeUsage{{ContainerName: container}}
	}
	compose := map[string]Volume{
		"data":        {Name: "data", resolvedName: "web_data"},
		"shared":      {Name: "shared", resolvedName: "company-share", External: true},
		"unused":      {Name: "unused", resolvedName: "web_unused"},
		"bind:./conf": {Name: "bind:./conf", Driver: "bind"},
	}
	owned := []ownedVolume{
		{key: "data", volume: &volume.Volume{Name: "web_data", Driver: "local"}},
		{key: "shared", volume: &volume.Volume{Name: "company-share", Driver: "nfs"}},
		{key: "0f3a", volume: &volume.Volume{Name: "0f3a", Driver: "local"}},
	}
	containers := map[string][]VolumeUsage{
		"web_data":      append(usedBy("web-app-1"), usedBy("web-worker-1")...),
		"company-share": usedBy("web-app-1"),
		"0f3a":          usedBy("web-db-1"),
		"bind:./conf":   usedBy("web-app-1"),
	}

	got := (&Service{}).mergeVolumeInformation(compose, owned, containers)

	want := []struct {
		name   string
		exists bool
		usedBy int
	}{
		{"0f3a", true, 1},
		{"bind:./conf", true, 1},
		{"data", true, 2},
		{"shared", true, 1},
		{"unused", false, 0},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d volumes, want %d: %+v", len(got), len(want), got)
	}
	for i, expected := range want {
		if got[i].Name != expected.name || got[i].Exists != expected.exists || len(got[i].UsedBy) != expected.usedBy {
			t.Errorf("volume %d: got %s exists=%v used by %d, want %+v",
				i, got[i].Name, got[i].Exists, len(got[i].UsedBy), expected)
		}
	}
}
