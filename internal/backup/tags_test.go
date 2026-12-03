package backup

import (
	"strings"
	"testing"
)

func TestTagValuesWithCommasAreRefusedBeforeABackupStarts(t *testing.T) {
	plain := []Component{{ID: "stack-directory"}, {ID: "volume:data"}}
	if err := checkTagValues(plain, "nightly (before upgrade)"); err != nil {
		t.Fatalf("plain values refused: %v", err)
	}
	if err := checkTagValues(plain, "hello, run:evil"); err == nil || !strings.Contains(err.Error(), "label") {
		t.Fatalf("label with a comma accepted: %v", err)
	}
	crafted := append(plain, Component{ID: "anonymous-volume:web:/x,component:secrets"})
	if err := checkTagValues(crafted, ""); err == nil || !strings.Contains(err.Error(), "anonymous-volume:web:/x,component:secrets") {
		t.Fatalf("component with a comma accepted: %v", err)
	}
}

func TestSnapshotsWithRepeatedComponentOrLabelMarkersAreNotIndexed(t *testing.T) {
	run := "run:0b8a4c3e-6f1d-4e7a-9c2b-1a2b3c4d5e6f"
	for _, tags := range [][]string{
		{run, "component:anonymous-volume:web:/x", "component:secrets"},
		{run, "component:volume:data", "label:hello", "label:other"},
	} {
		if _, _, _, claimed, err := splitSnapshotTags(tags); !claimed || err == nil {
			t.Errorf("tags %v: claimed=%v err=%v, want a refusal", tags, claimed, err)
		}
	}
	runID, label, component, claimed, err := splitSnapshotTags([]string{run, "component:secrets", "label:nightly"})
	if err != nil || !claimed || runID == "" || label != "nightly" || component != "secrets" {
		t.Fatalf("well-formed tags: %q %q %q %v %v", runID, label, component, claimed, err)
	}
}
