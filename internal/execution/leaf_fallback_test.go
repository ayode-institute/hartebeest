package execution

import (
	"testing"

	"github.com/ayode-institute/hartebeest/internal/registry"
)

func TestResolveLeafFallsBackToPlanningIssueBeforeSelection(t *testing.T) {
	root := t.TempDir()
	leaf, err := registry.Leaf(root, "project", 1)
	if err != nil {
		t.Fatal(err)
	}
	planning := planningRecord{
		RegistryRoot: root, RegistryLeaf: leaf,
		IssueRef: "owner/project#1", Project: "project", Issue: 1,
	}
	gotLeaf, gotRef, err := resolveLeaf(planning, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if gotLeaf != leaf || gotRef != "owner/project#1" {
		t.Fatalf("leaf=%q ref=%q", gotLeaf, gotRef)
	}
}
