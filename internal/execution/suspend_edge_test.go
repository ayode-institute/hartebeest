// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A disposition that finds an external blocker parks in place through a
// machine-declared suspending edge. The visit is not completed, the workflow
// records a dependency suspension, and resuming after the blocker clears runs
// the disposition again rather than spending a planning visit or counting a
// completed review cycle.
func TestSuspendEdgeParksInPlaceWithoutCompletingTheVisit(t *testing.T) {
	raw, err := os.ReadFile("../../examples/machine.json")
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	document["requireHandoff"] = true
	states := document["states"].(map[string]any)
	disposition := states["disposition"].(map[string]any)
	next := disposition["next"].([]any)
	next = append(next, map[string]any{
		"to": "disposition",
		"when": []any{map[string]any{
			"evidence": "work.disposition", "field": "outcome", "equals": "parked",
		}},
		"suspend": map[string]any{
			"reason":    "dependency",
			"evidence":  "work.disposition",
			"dependsOn": "dependsOn",
			"wakeWhen":  "wakeWhen",
			"finding":   "reason",
		},
	})
	disposition["next"] = next
	machineBytes, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	fixture := newFixtureWithMachine(t, []string{
		handoffReply("selected-1", "work.selected", "artifact-selected.json",
			`{"to":"disposition","for":"router","summary":"The selection was rejected; disposition decides."}`),
		evidenceReply("disposition-1", "work.disposition", "artifact-parked.json"),
		handoffReply("disposition-2", "work.disposition", "artifact-closed-decision.json",
			`{"to":"closed","for":"router","summary":"The dependency cleared; record completion."}`),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}, "", string(machineBytes))
	freezeWorkflowStateDir(t, fixture)
	for name, body := range map[string]string{
		"artifact-selected.json":        `{"outcome":"rejected"}`,
		"artifact-parked.json":          `{"outcome":"parked","dependsOn":"owner/dependency#7","wakeWhen":"terminal","reason":"waiting for the external tool"}`,
		"artifact-closed-decision.json": `{"outcome":"close"}`,
	} {
		if err := os.WriteFile(filepath.Join(fixture.target, name), []byte(body+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err == nil || outcome.Stopped != "disposition-1" || !strings.Contains(err.Error(), "suspended in place") {
		t.Fatalf("Run = %+v %v, want a suspension at disposition-1", outcome, err)
	}
	workflow, readErr := readWorkflowRecord(planningFromFixture(t, fixture))
	if readErr != nil || workflow == nil || workflow.Status != StatusSuspended || workflow.State != "disposition" ||
		workflow.Suspension == nil || workflow.Suspension.Reason != ReasonDependency ||
		workflow.Suspension.Dependency == nil ||
		workflow.Suspension.Dependency.DependsOn != "owner/dependency#7" ||
		workflow.Suspension.Dependency.WakeWhen != "terminal" ||
		workflow.Suspension.Finding != "waiting for the external tool" {
		t.Fatalf("workflow = %+v err = %v, want a dependency suspension at disposition", workflow, readErr)
	}
	journal, journalErr := OpenJournal(filepath.Join(outcome.RunDir, "journal.jsonl"))
	if journalErr != nil {
		t.Fatal(journalErr)
	}
	entries := journal.Entries()
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	if got := completedEntries(entries); got != 1 {
		t.Fatalf("completed entries = %d, want only the selection visit (parked disposition is not completed)", got)
	}
	if got := completedEntriesForState(entries, "disposition"); got != 0 {
		t.Fatalf("completed disposition visits = %d, want 0", got)
	}

	// After the dependency clears, the disposition state re-enters and completes.
	resumed, err := Run(context.Background(), fixture.options(outcome.RoutePath))
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if resumed.Terminal != "closed" {
		t.Fatalf("resumed terminal = %q, want closed", resumed.Terminal)
	}
	journal, err = OpenJournal(filepath.Join(outcome.RunDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	if got := completedEntriesForState(journal.Entries(), "disposition"); got != 1 {
		t.Fatalf("completed disposition visits after resume = %d, want 1 (the parked attempt did not count)", got)
	}
}

func completedEntriesForState(entries []Entry, state string) int {
	count := 0
	for _, entry := range entries {
		if entry.Outcome == "completed" && entry.State == state {
			count++
		}
	}
	return count
}
