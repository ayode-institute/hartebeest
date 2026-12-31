// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package planner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPlanFreezesMachineWorkloadControlsIntoAcceptedRoute(t *testing.T) {
	raw, err := os.ReadFile("../../examples/machine.json")
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	states, _ := document["states"].(map[string]any)
	for name, rawState := range states {
		state, _ := rawState.(map[string]any)
		if state == nil {
			continue
		}
		switch name {
		case "implemented":
			state["workloadCGroup"] = "builder"
			state["concurrencyLimitGroup"] = "compute"
		default:
			state["workloadCGroup"] = "default"
			state["concurrencyLimitGroup"] = "standard"
		}
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	machinePath := filepath.Join(t.TempDir(), "machine.json")
	if err := os.WriteFile(machinePath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	reply := routeDocument(t, machinePath, "Resolve issue #8121 from repo")
	options := fixture(t, string(reply))
	options.MachinePath = machinePath
	outcome, err := Plan(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Refusal != nil || outcome.Route == nil {
		t.Fatalf("outcome = %+v", outcome)
	}
	if got := outcome.Route.Steps["implemented"].WorkloadCGroup; got != "builder" {
		t.Fatalf("planned implemented workloadCGroup = %q, want builder", got)
	}
	if got := outcome.Route.Steps["implemented"].ConcurrencyLimitGroup; got != "compute" {
		t.Fatalf("planned implemented concurrencyLimitGroup = %q, want compute", got)
	}
	acceptedBody, err := os.ReadFile(outcome.RoutePath)
	if err != nil {
		t.Fatal(err)
	}
	var accepted struct {
		Steps map[string]struct {
			WorkloadCGroup        string `json:"workloadCGroup"`
			ConcurrencyLimitGroup string `json:"concurrencyLimitGroup"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(acceptedBody, &accepted); err != nil {
		t.Fatal(err)
	}
	if accepted.Steps["implemented"].WorkloadCGroup != "builder" ||
		accepted.Steps["implemented"].ConcurrencyLimitGroup != "compute" {
		t.Fatalf("accepted route workload controls = %+v", accepted.Steps["implemented"])
	}
	if accepted.Steps["selected"].WorkloadCGroup != "default" ||
		accepted.Steps["selected"].ConcurrencyLimitGroup != "standard" {
		t.Fatalf("accepted default workload controls = %+v", accepted.Steps["selected"])
	}
}
