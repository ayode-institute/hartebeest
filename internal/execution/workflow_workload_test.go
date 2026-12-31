// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestRecordWorkflowCarriesDeclaredWorkloadControls(t *testing.T) {
	raw, err := os.ReadFile("../../examples/machine.json")
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	states, _ := document["states"].(map[string]any)
	implemented, _ := states["implemented"].(map[string]any)
	if implemented == nil {
		t.Fatal("examples/machine.json has no implemented state")
	}
	implemented["workloadCGroup"] = "builder"
	implemented["concurrencyLimitGroup"] = "compute"
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	machinePath := filepath.Join(t.TempDir(), "machine.json")
	if err := os.WriteFile(machinePath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	planning := workflowPlanning(t)
	planning.MachinePath = machinePath
	recordWorkflow(planning, "implemented-1", "inst-1", WorkflowRecord{
		State: "implemented", StateKind: "work", Status: StatusRunning,
	}, nil)
	workflow, err := readWorkflowRecord(planning)
	if err != nil {
		t.Fatal(err)
	}
	if workflow == nil || workflow.WorkloadCGroup != "builder" || workflow.ConcurrencyLimitGroup != "compute" {
		t.Fatalf("workflow = %+v, want declared workload controls", workflow)
	}
}
