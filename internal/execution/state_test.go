// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/registry"
)

func writeLeafRecord(t *testing.T, runDir, registryRoot, repository string, number int) string {
	t.Helper()
	leaf, err := registry.Leaf(registryRoot, repository, number)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Ensure(leaf); err != nil {
		t.Fatal(err)
	}
	record, err := json.Marshal(leafRecord{
		Version: leafRecordVersion, Project: repository, Issue: number,
		Ref: fmt.Sprintf("owner/%s#%d", repository, number), Leaf: leaf,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, leafFile), append(record, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	return leaf
}

// The sequence is the leaf's next integer, and the same run/step/outcome is
// never appended twice: a repeated stop or a replayed journal cannot duplicate
// a transition.
func TestStateWriterAssignsMonotonicSequenceAndDeduplicates(t *testing.T) {
	leaf := t.TempDir()
	now := func() time.Time { return time.Date(2026, 12, 8, 3, 18, 45, 0, time.UTC) }
	writer := newStateWriter(leaf, "owner/project#1", "run-1", "host-a", now)
	row := StateRow{Step: "selected-1", Agent: "router", From: "start", To: "selected", Outcome: "completed"}
	if err := writer.append(row); err != nil {
		t.Fatal(err)
	}
	if err := writer.append(row); err != nil {
		t.Fatal(err)
	}
	second := StateRow{Step: "selected-2", Agent: "router", From: "selected", To: "selected", Outcome: "stopped", Reason: "work stopped"}
	if err := writer.append(second); err != nil {
		t.Fatal(err)
	}
	rows, err := readStateRows(leaf)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d: %+v", len(rows), rows)
	}
	if rows[0].Seq != 1 || rows[1].Seq != 2 {
		t.Fatalf("seq = %d, %d", rows[0].Seq, rows[1].Seq)
	}
	if rows[0].V != stateRowVersion || rows[0].Issue != "owner/project#1" || rows[0].Run != "run-1" || rows[0].Host != "host-a" {
		t.Fatalf("identity = %+v", rows[0])
	}
	if rows[1].From != rows[1].To || rows[1].Outcome != "stopped" {
		t.Fatalf("a stopped row left its state: %+v", rows[1])
	}
	if rows[0].TS != "2026-12-08T03:18:45Z" {
		t.Fatalf("ts = %q", rows[0].TS)
	}
}

func TestStateReaderSkipsSassabyMetadataTrailer(t *testing.T) {
	leaf := t.TempDir()
	now := func() time.Time { return time.Date(2026, 12, 8, 3, 18, 45, 0, time.UTC) }
	writer := newStateWriter(leaf, "owner/project#1", "run-1", "host-a", now)
	if err := writer.append(StateRow{Step: "selected-1", Agent: "router", From: "triaged", To: "planned", Outcome: "completed"}); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(filepath.Join(leaf, stateCollection), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.WriteString("{\"_metadata\":{\"fileVersion\":\"fixture\"}}\n"); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	rows, err := readStateRows(leaf)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Seq != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	latest, err := latestStateRow(leaf)
	if err != nil || latest == nil || latest.Step != "selected-1" {
		t.Fatalf("latest = %+v %v", latest, err)
	}
}

// A completion row names the edge the journal recorded; a terminal completion
// names the terminal and sets terminal; a stop writes from == to.
func TestStateRowsFromJournalReconstructEveryTransition(t *testing.T) {
	document, err := machine.Parse([]byte(`{"version":2,"id":"m","start":"selected",
      "states":{
        "selected":{"agents":["r"],"next":["delivered"],"exit":["e"]},
        "delivered":{"agents":["r"],"next":[],"exit":["f"]}},
      "terminalStates":["delivered"],"maxVisits":1}`))
	if err != nil {
		t.Fatal(err)
	}
	entries := []Entry{
		{Outcome: "completed", StepID: "selected-1", State: "selected", Agent: "router", Evidence: []EvidenceRecord{{Name: "e", Artifact: "/run/e.json"}}},
		{Outcome: "routed", FromState: "selected", ToState: "delivered", Reason: `work.selected.outcome equals "selected"`},
		{Outcome: "completed", StepID: "closed-1", State: "delivered", Agent: "router"},
	}
	rows := stateRowsFromJournal(entries, document)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].From != "selected" || rows[0].To != "delivered" || rows[0].Terminal {
		t.Fatalf("routed row = %+v", rows[0])
	}
	if rows[0].Decision != "selected" || !strings.Contains(rows[0].Reason, "work.selected.outcome") {
		t.Fatalf("decision = %q reason = %q", rows[0].Decision, rows[0].Reason)
	}
	if !rows[1].Terminal || rows[1].To != "delivered" {
		t.Fatalf("terminal row = %+v", rows[1])
	}

	stopped := stateRowsFromJournal([]Entry{
		{Outcome: "stopped", StepID: "implemented-1", State: "implemented", Agent: "implementer", Reason: "evidence missing"},
	}, document)
	if len(stopped) != 1 || stopped[0].From != "implemented" || stopped[0].To != "implemented" ||
		stopped[0].Outcome != "stopped" || stopped[0].Terminal {
		t.Fatalf("stopped row = %+v", stopped)
	}
}

// Reconciliation is the contract's repair path: the journal implies two
// transitions, the leaf holds none, and running it twice must not duplicate
// them.
func TestReconcileStateFillsMissingRowsIdempotently(t *testing.T) {
	registryRoot := filepath.Join(t.TempDir(), "registry")
	runDir := t.TempDir()
	planning := planningRecord{Version: 1, RunID: "run-1", RegistryRoot: registryRoot}
	leaf := writeLeafRecord(t, runDir, registryRoot, "project", 1)
	document, err := machine.Parse([]byte(`{"version":2,"id":"m","start":"selected",
      "states":{
        "selected":{"agents":["r"],"next":["delivered"],"exit":["e"]},
        "delivered":{"agents":["r"],"next":[],"exit":["f"]}},
      "terminalStates":["delivered"],"maxVisits":1}`))
	if err != nil {
		t.Fatal(err)
	}
	entries := []Entry{
		{Outcome: "completed", StepID: "selected-1", State: "selected", Agent: "router", At: "2026-12-08T03:00:00Z"},
		{Outcome: "routed", FromState: "selected", ToState: "delivered", Reason: "unconditional", At: "2026-12-08T03:00:00Z"},
		{Outcome: "completed", StepID: "closed-1", State: "delivered", Agent: "router", At: "2026-12-08T04:00:00Z"},
	}
	now := func() time.Time { return time.Date(2026, 12, 8, 5, 0, 0, 0, time.UTC) }
	reconcileState(planning, runDir, entries, document, now)
	reconcileState(planning, runDir, entries, document, now)
	rows, err := readStateRows(leaf)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("reconcile appended %d rows: %+v", len(rows), rows)
	}
	if rows[0].Seq != 1 || rows[1].Seq != 2 || !rows[1].Terminal || rows[1].To != "delivered" {
		t.Fatalf("rows = %+v", rows)
	}
	latest, err := latestStateRow(leaf)
	if err != nil || latest == nil || latest.Step != "closed-1" {
		t.Fatalf("latest = %+v %v", latest, err)
	}
}

// The row's JSON tags are the cross-repository contract. This test fails when a
// field is renamed without updating the declared set the readers share.
func TestStateRowMatchesTheDeclaredContract(t *testing.T) {
	row := reflect.TypeOf(StateRow{})
	declared := map[string]bool{}
	for _, field := range registry.StateFields {
		declared[field] = true
	}
	seen := map[string]bool{}
	for index := 0; index < row.NumField(); index++ {
		tag := strings.Split(row.Field(index).Tag.Get("json"), ",")[0]
		if tag == "" || tag == "-" {
			t.Fatalf("field %s carries no json name", row.Field(index).Name)
		}
		if !declared[tag] {
			t.Fatalf("StateRow field %q is not in registry.StateFields", tag)
		}
		seen[tag] = true
	}
	for _, field := range registry.StateFields {
		if !seen[field] {
			t.Fatalf("registry.StateFields names %q, which StateRow does not carry", field)
		}
	}
	if len(registry.StateOutcomes) != 4 {
		t.Fatalf("state outcomes = %v", registry.StateOutcomes)
	}
}

// A registry that cannot be written is logged and the route continues: the
// journal is the authority, and an append failure must never stop the work.
func TestStateAppendFailureIsLoggedAndIgnored(t *testing.T) {
	notADirectory := filepath.Join(t.TempDir(), "leaf")
	if err := os.WriteFile(notADirectory, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var logged []string
	original := warnState
	warnState = func(format string, args ...any) {
		logged = append(logged, format)
	}
	defer func() { warnState = original }()
	writer := newStateWriter(notADirectory, "owner/project#1", "run-1", "host", time.Now)
	if err := writer.append(StateRow{Step: "s-1", Outcome: "completed", From: "s", To: "t"}); err == nil {
		t.Fatal("a write into a file was accepted as a leaf")
	}
	appendCompletedState(planningRecord{RunID: "run-1"}, notADirectory, "owner/project#1",
		"s-1", "router", "", "s", "t", "", "unconditional", nil, 0, false, time.Now)
	if len(logged) == 0 {
		t.Fatal("the append failure was silent")
	}
}
