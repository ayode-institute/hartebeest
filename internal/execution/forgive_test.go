// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/route"
)

func forgiveFixture(t *testing.T) string {
	t.Helper()
	runDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(runDir, "planning.json"), []byte(
		`{"version":1,"runId":"run-fixture","configPath":"/c","machinePath":"/m","cwd":"/w","stateRoot":"/s","sassabyRoot":"/r","plannerAgent":"agent-planning"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	journal, err := OpenJournal(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 2; index++ {
		if err := journal.Append(Entry{RunID: "run-fixture", StepID: "plan-reviewed-1", State: "plan-reviewed",
			Outcome: "stopped", Failure: "work", Reason: "reply refused: prose precedes the JSON object",
			At: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
			t.Fatal(err)
		}
	}
	journal.Close()
	return runDir
}

// A stop the harness caused is not the work's fault, and a budget that counts it
// abandons a plan three reviews had narrowed to one open question.
func TestForgiveAppendsAnExonerationAndReplayChargesTheStateLess(t *testing.T) {
	runDir := forgiveFixture(t)
	state, err := Forgive(context.Background(), ForgiveOptions{
		RunDir: runDir, StepID: "plan-reviewed-1",
		Reason: "the reply parser refused a well-formed answer for the sentence before it (v0.7.15)",
	})
	if err != nil {
		t.Fatalf("forgive: %v", err)
	}
	if state != "plan-reviewed" {
		t.Fatalf("state = %q", state)
	}
	journal, err := OpenJournalRead(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	exonerated := 0
	for _, entry := range journal.Entries() {
		if entry.Outcome == "exonerated" {
			exonerated++
			if entry.Reason == "" {
				t.Fatal("the exoneration carries no reason")
			}
		}
	}
	if exonerated != 1 {
		t.Fatalf("exonerations = %d, want 1", exonerated)
	}
}

func TestForgiveRefusesWhatItCannotHonestlyDo(t *testing.T) {
	runDir := forgiveFixture(t)
	cases := map[string]ForgiveOptions{
		"no reason":    {RunDir: runDir, StepID: "plan-reviewed-1"},
		"no such step": {RunDir: runDir, StepID: "planned-9", Reason: "x"},
		"not a stop":   {RunDir: runDir, StepID: "", Reason: "x"},
	}
	for name, options := range cases {
		if _, err := Forgive(context.Background(), options); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	if _, err := Forgive(context.Background(), ForgiveOptions{RunDir: runDir, StepID: "plan-reviewed-1", Reason: "harness"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Forgive(context.Background(), ForgiveOptions{RunDir: runDir, StepID: "plan-reviewed-1", Reason: "twice"}); err == nil ||
		!strings.Contains(err.Error(), "already been exonerated") {
		t.Fatalf("a second exoneration was accepted: %v", err)
	}
}

// Replay is where the budget is computed, so exoneration has to reach it.
func TestReplayStopsChargingAnExoneratedStop(t *testing.T) {
	document := &machine.Machine{
		MaxVisits: 6,
		States: map[string]machine.State{
			"reviewed": {Agents: []string{"reviewer"}, Next: []machine.Edge{{To: "done"}}},
			"done":     {Agents: []string{"writer"}},
		},
	}
	accepted := &route.Route{Entry: "reviewed", Steps: map[string]route.Step{"reviewed": {Agent: "reviewer", Objective: "o"}}}
	stopped := func(id string) Entry {
		return Entry{StepID: id, State: "reviewed", Outcome: "stopped", Failure: "work"}
	}
	entries := []Entry{stopped("reviewed-1"), stopped("reviewed-2"), stopped("reviewed-3")}
	position, current, _, err := replay(document, accepted, entries)
	if err != nil {
		t.Fatal(err)
	}
	if current != "reviewed" {
		t.Fatalf("current = %q", current)
	}
	if used := position.retryBudgetUsed("reviewed"); used != 3 {
		t.Fatalf("budget used = %d, want 3", used)
	}
	entries = append(entries, Entry{StepID: "reviewed-2", State: "reviewed", Outcome: "exonerated", Reason: "harness"})
	position, _, _, err = replay(document, accepted, entries)
	if err != nil {
		t.Fatal(err)
	}
	if used := position.retryBudgetUsed("reviewed"); used != 2 {
		t.Fatalf("an exonerated stop still spends the budget: used = %d, want 2", used)
	}
}
