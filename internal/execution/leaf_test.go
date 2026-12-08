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
	"strings"
	"testing"
	"time"
)

func leafFixture(t *testing.T) (planningRecord, string, string) {
	t.Helper()
	runDir := t.TempDir()
	instanceDir := t.TempDir()
	planning := planningRecord{Version: 1, RunID: "run-fixture", RegistryRoot: filepath.Join(t.TempDir(), "registry")}
	return planning, runDir, instanceDir
}

func writeSelection(t *testing.T, instanceDir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(instanceDir, "issue.selected.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Before the plan has selected an issue there is nothing to address, and that is
// not an error: the run has to reach its triage step before it can have a leaf.
func TestResolveLeafWaitsForTheSelection(t *testing.T) {
	planning, runDir, instanceDir := leafFixture(t)
	leaf, ref, err := resolveLeaf(planning, runDir, instanceDir)
	if err != nil {
		t.Fatalf("no selection yet was an error: %v", err)
	}
	if leaf != "" || ref != "" {
		t.Fatalf("leaf = %q ref = %q, want none", leaf, ref)
	}
}

// The leaf is computed once, created owner-only, and recorded so a resumed run
// lands on the same address even if the selection is rewritten.
func TestResolveLeafRecordsTheAddressOnce(t *testing.T) {
	planning, runDir, instanceDir := leafFixture(t)
	writeSelection(t, instanceDir,
		`{"v":1,"repository":"ayode-institute/blesbok","issues":[{"number":1,"selected":true},{"number":2,"selected":false}]}`)
	leaf, ref, err := resolveLeaf(planning, runDir, instanceDir)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(planning.RegistryRoot, "blesbok", "00", "00", "00", "01", "blesbok-00000001")
	if leaf != want {
		t.Fatalf("leaf = %q, want %q", leaf, want)
	}
	if ref != "ayode-institute/blesbok#1" {
		t.Fatalf("ref = %q, want ayode-institute/blesbok#1", ref)
	}
	info, err := os.Stat(leaf)
	if err != nil {
		t.Fatalf("the leaf was not created: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		t.Fatalf("leaf mode = %04o, want 0700", mode)
	}

	// A rewritten selection does not move an address that has already been served.
	writeSelection(t, instanceDir,
		`{"v":1,"repository":"ayode-institute/blesbok","issues":[{"number":2,"selected":true}]}`)
	again, againRef, err := resolveLeaf(planning, runDir, instanceDir)
	if err != nil {
		t.Fatal(err)
	}
	if again != leaf || againRef != ref {
		t.Fatalf("a rewritten selection moved the address: %q %q, want %q %q", again, againRef, leaf, ref)
	}
}

// A record that disagrees with the address function is the silent two-leaves
// failure, so it is a refusal rather than a quiet preference for one of them.
func TestResolveLeafRefusesARecordThatDisagreesWithTheAddress(t *testing.T) {
	planning, runDir, instanceDir := leafFixture(t)
	record := leafRecord{Version: leafRecordVersion, Project: "blesbok", Issue: 1, Ref: "ayode-institute/blesbok#1",
		Leaf: filepath.Join(planning.RegistryRoot, "blesbok", "00", "00", "00", "02", "blesbok-00000002")}
	encoded, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, leafFile), encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = resolveLeaf(planning, runDir, instanceDir)
	if err == nil {
		t.Fatal("a record naming another issue's leaf was accepted")
	}
	if !strings.Contains(err.Error(), "disagree") {
		t.Fatalf("the refusal does not name the disagreement: %v", err)
	}
}

// A selection that selects two issues is refused before another instance starts.
func TestResolveLeafRefusesTwoIssues(t *testing.T) {
	planning, runDir, instanceDir := leafFixture(t)
	writeSelection(t, instanceDir,
		`{"v":1,"repository":"ayode-institute/blesbok","issues":[{"number":1,"selected":true},{"number":2,"selected":true}]}`)
	_, _, err := resolveLeaf(planning, runDir, instanceDir)
	if err == nil {
		t.Fatal("two selected issues were accepted")
	}
	if !strings.Contains(err.Error(), "umbrella") {
		t.Fatalf("the refusal does not name the remedy: %v", err)
	}
}

// The dispatcher reports a single-issue decision flat, naming `issue` beside the
// `selected` verdict. That is the same set of one, and the run must be addressed
// from it: the step that wrote it has completed, so a refusal here stops the run
// after the decision.
func TestResolveLeafReadsTheFlatSingleIssueForm(t *testing.T) {
	planning, runDir, instanceDir := leafFixture(t)
	writeSelection(t, instanceDir,
		`{"selected":true,"issue":1,"repository":"ayode-institute/blesbok","verdict":"selected","reason":"ready"}`)
	leaf, ref, err := resolveLeaf(planning, runDir, instanceDir)
	if err != nil {
		t.Fatalf("the flat single-issue selection was refused: %v", err)
	}
	if ref != "ayode-institute/blesbok#1" {
		t.Fatalf("ref = %q, want ayode-institute/blesbok#1", ref)
	}
	if _, err := os.Stat(filepath.Join(runDir, leafFile)); err != nil {
		t.Fatalf("the leaf record was not written: %v", err)
	}
	if leaf != filepath.Join(planning.RegistryRoot, "blesbok", "00", "00", "00", "01", "blesbok-00000001") {
		t.Fatalf("leaf = %q", leaf)
	}
}

// A dispatcher that declines the one issue it was given still leaves the run
// addressed to it: the abandoned row is that issue's outcome, so the leaf it is
// written into must exist.
func TestResolveLeafAddressesADeclinedIssue(t *testing.T) {
	planning, runDir, instanceDir := leafFixture(t)
	writeSelection(t, instanceDir,
		`{"selected":false,"issue":1,"repository":"ayode-institute/blesbok","verdict":"declined"}`)
	leaf, ref, err := resolveLeaf(planning, runDir, instanceDir)
	if err != nil {
		t.Fatalf("a declined single issue lost its address: %v", err)
	}
	if ref != "ayode-institute/blesbok#1" {
		t.Fatalf("ref = %q, want ayode-institute/blesbok#1", ref)
	}
	if leaf != filepath.Join(planning.RegistryRoot, "blesbok", "00", "00", "00", "01", "blesbok-00000001") {
		t.Fatalf("leaf = %q", leaf)
	}
}

// A run whose post-completion resolution failed has the selection but no leaf
// record. A resume completes the record from the step that wrote the selection,
// so @state reconciliation and every later launch have an address.
func TestCompleteLeafRecordUsesTheCompletedStepsSelection(t *testing.T) {
	planning, runDir, _ := leafFixture(t)
	planning.Project, planning.Issue = "blesbok", 1
	planning.RegistryLeaf = filepath.Join(planning.RegistryRoot, "blesbok", "00", "00", "00", "01", "blesbok-00000001")
	planning.IssueRef = "ayode-institute/blesbok#1"
	instanceDir := filepath.Join(runDir, "steps", "triaged-1")
	if err := os.MkdirAll(instanceDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeSelection(t, instanceDir, `{"selected":true,"issue":1,"repository":"ayode-institute/blesbok"}`)
	entries := []Entry{{StepID: "triaged-1", State: "triaged", Outcome: "completed", InstanceRunDir: instanceDir}}
	completeLeafRecord(planning, runDir, entries)
	raw, err := os.ReadFile(filepath.Join(runDir, leafFile))
	if err != nil {
		t.Fatalf("the leaf record was not completed: %v", err)
	}
	var record leafRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	if record.Ref != "ayode-institute/blesbok#1" || record.Leaf != planning.RegistryLeaf || record.Version != leafRecordVersion {
		t.Fatalf("record = %+v", record)
	}
}

// A stop recorded between a completed visit and the next launch has no instance
// directory to carry a selection. The planning issue is still the run's address,
// so the stop must not vanish for want of one.
func TestResolveLeafWithoutAnInstanceUsesThePlanningIssue(t *testing.T) {
	planning, runDir, _ := leafFixture(t)
	planning.Project, planning.Issue = "blesbok", 1
	planning.RegistryLeaf = filepath.Join(planning.RegistryRoot, "blesbok", "00", "00", "00", "01", "blesbok-00000001")
	planning.IssueRef = "ayode-institute/blesbok#1"
	leaf, ref, err := resolveLeaf(planning, runDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if leaf != planning.RegistryLeaf || ref != planning.IssueRef {
		t.Fatalf("leaf = %q ref = %q, want the planning issue %q %q", leaf, ref, planning.RegistryLeaf, planning.IssueRef)
	}
}

// A stopped row belongs to the leaf the caller resolved, which may be the
// planning issue rather than a recorded selection.
func TestAppendStoppedStateWritesTheGivenLeaf(t *testing.T) {
	planning, _, _ := leafFixture(t)
	leaf := filepath.Join(planning.RegistryRoot, "blesbok-00000001")
	if err := os.MkdirAll(leaf, 0o700); err != nil {
		t.Fatal(err)
	}
	where := Entry{StepID: "fixing-2", State: "fixing", Agent: "agent-fixer",
		Outcome: "stopped", Reason: "handoff entry is 207 bytes; the limit is 200"}
	appendStoppedState(planning, leaf, "ayode-institute/blesbok#1", where, "", time.Now)
	rows, err := readStateRows(leaf)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Outcome != "stopped" || rows[0].From != "fixing" || rows[0].To != "fixing" {
		t.Fatalf("rows = %+v", rows)
	}
}
