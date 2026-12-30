package maintenance

import (
	"reflect"
	"testing"

	dockercontainer "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
)

func containerWith(state string, volumes ...string) *dockercontainer.Summary {
	summary := &dockercontainer.Summary{
		ID:      "sha256:c1",
		Names:   []string{"/web"},
		ImageID: "sha256:i1",
		State:   state,
		NetworkSettings: &dockercontainer.NetworkSettingsSummary{
			Networks: map[string]*network.EndpointSettings{"front": {}, "back": {}},
		},
	}
	for _, name := range volumes {
		summary.Mounts = append(summary.Mounts, dockercontainer.MountPoint{Type: mount.TypeVolume, Name: name})
	}
	return summary
}

func TestContainerSummaryNamesWhatAContainerUses(t *testing.T) {
	container := containerWith("running", "data", "cache")
	container.Mounts = append(container.Mounts, dockercontainer.MountPoint{Type: mount.TypeBind, Source: "/etc"})

	got := containerSummaryFrom([]*dockercontainer.Summary{container}).Containers[0]

	if got.ImageID != "i1" {
		t.Errorf("ImageID = %q, want i1", got.ImageID)
	}
	if want := []string{"cache", "data"}; !reflect.DeepEqual(got.Volumes, want) {
		t.Errorf("Volumes = %v, want %v", got.Volumes, want)
	}
	if want := []string{"back", "front"}; !reflect.DeepEqual(got.Networks, want) {
		t.Errorf("Networks = %v, want %v", got.Networks, want)
	}
}

func TestContainerSummaryReportsNothingUsedAsEmptyLists(t *testing.T) {
	got := containerSummaryFrom([]*dockercontainer.Summary{{ID: "c1"}}).Containers[0]
	if got.Volumes == nil || got.Networks == nil {
		t.Errorf("Volumes = %v, Networks = %v, want empty lists", got.Volumes, got.Networks)
	}
}

func TestVolumeSummaryListsVolumesDockerDoesNotMeasure(t *testing.T) {
	share := map[string]string{"type": "nfs"}
	listed := []*volume.Volume{
		{Name: "data", Driver: "local"},
		{Name: "share", Driver: "local", Options: share},
		{Name: "old-share", Driver: "local", Options: share},
	}
	measured := []*volume.Volume{
		{Name: "data", Driver: "local", UsageData: &volume.UsageData{Size: 100, RefCount: 0}},
	}
	containers := []*dockercontainer.Summary{containerWith("exited", "share")}

	got := volumeSummaryFrom(listed, measured, containers)

	byName := map[string]VolumeInfo{}
	for _, info := range got.Volumes {
		byName[info.Name] = info
	}
	if len(byName) != 3 {
		t.Fatalf("listed %d volumes, want 3", len(byName))
	}
	if byName["share"].Size != -1 || byName["share"].Unused {
		t.Errorf("share = %+v, want an unknown size and in use", byName["share"])
	}
	if !byName["old-share"].Unused {
		t.Error("old-share is mounted by nothing and must be unused")
	}
	if removal := byName["old-share"].Removal; removal != RemovalNever {
		t.Errorf("old-share removal = %q, docker volume prune never removes it", removal)
	}
	if want := (Amount{Count: 3, Size: 100}); got.Total != want {
		t.Errorf("Total = %+v, want %+v", got.Total, want)
	}
	if want := (Amount{Count: 2, Size: 100}); got.Unused != want {
		t.Errorf("Unused = %+v, want %+v", got.Unused, want)
	}
}
