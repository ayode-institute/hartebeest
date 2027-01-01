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
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/config"
	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/preflight"
)

func headTestMachine(t *testing.T, mayAdvance bool) *machine.Machine {
	t.Helper()
	document := `{"version":2,"id":"head-test","start":"implementing",
      "states":{
        "implementing":{"agents":["implementer"],"next":["done"],"exit":["change.checkpointed"]},
        "done":{"agents":["implementer"],"next":[],"exit":["route.closed"]}},
      "terminalStates":["done"],"maxVisits":2}`
	if mayAdvance {
		document = strings.Replace(document,
			`"implementing":{"agents":["implementer"],`,
			`"implementing":{"agents":["implementer"],"mayAdvanceHead":true,`, 1)
	}
	m, err := machine.Parse([]byte(document))
	if err != nil {
		t.Fatalf("machine: %v", err)
	}
	return m
}

func TestHeadTransitionFromJournalRequiresDeclaredStateChain(t *testing.T) {
	const h1, h2, h3 = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222", "3333333333333333333333333333333333333333"
	allowed := headTestMachine(t, true)
	entry := func(state string, before, after string) Entry {
		return Entry{Outcome: "completed", State: state, StepID: state + "-1",
			WorktreeHead: &WorktreeHeadRecord{Before: before, After: after}}
	}
	source, ok := headTransitionFromJournal(h1, h2, []Entry{entry("implementing", h1, h2)}, allowed)
	if !ok || !strings.Contains(source, `state "implementing" step "implementing-1"`) {
		t.Fatalf("accepted = %t source = %q", ok, source)
	}
	if _, ok := headTransitionFromJournal(h1, h2, []Entry{entry("implementing", h1, h2)}, headTestMachine(t, false)); ok {
		t.Fatal("an undeclared head transition was accepted")
	}
	if _, ok := headTransitionFromJournal(h1, h3, []Entry{entry("implementing", h1, h2)}, allowed); ok {
		t.Fatal("a head with no journaled transition was accepted")
	}
	if _, ok := headTransitionFromJournal(h1, h3, []Entry{
		entry("implementing", h1, h2),
		entry("implementing", h2, h3),
	}, allowed); !ok {
		t.Fatal("a chained declared transition was refused")
	}
	if _, ok := headTransitionFromJournal(h2, h3, []Entry{
		entry("implementing", h1, h2),
		entry("implementing", h2, h3),
	}, allowed); !ok {
		t.Fatal("a new transition after an already-refreshed preparation was refused")
	}
	if _, err := observedWorktreeHeadTransition("implementing", allowed.States["implementing"], h1, h2); err != nil {
		t.Fatalf("declared head transition refused: %v", err)
	}
	if _, err := observedWorktreeHeadTransition("done", allowed.States["done"], h1, h2); err == nil {
		t.Fatal("undeclared head transition was accepted")
	}
}

func TestReconcilePreparationHeadRefreshesOnlyForJournaledTransition(t *testing.T) {
	worktree := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "agents.json"},
		{"-c", "user.email=fixture@example.invalid", "-c", "user.name=Fixture", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture"},
	} {
		if args[0] == "add" {
			if err := os.WriteFile(filepath.Join(worktree, "agents.json"), []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		runHeadGit(t, worktree, args...)
	}
	h1 := runHeadGit(t, worktree, "rev-parse", "HEAD")
	fakePuku := buildWorktreeHeadFakePuku(t)
	t.Setenv("PUKU_BIN", fakePuku)
	runDir := t.TempDir()
	stateRoot := t.TempDir()
	preparation, err := preflight.Prepare(context.Background(), preflight.Options{
		Worktree: worktree, ConfigPath: "agents.json", StateRoot: stateRoot,
		IssueRef: "owner/project#1", RunID: "run-head", RunDir: runDir,
	})
	if err != nil || preparation == nil || len(preparation.Bytes) == 0 {
		t.Fatalf("Prepare: %v %+v", err, preparation)
	}
	recordPath := "inputs/preparation.json"
	if err := os.MkdirAll(filepath.Join(runDir, "inputs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, recordPath), preparation.Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	summary := preparation.Summary
	summary.RecordPath = recordPath
	configuration, err := config.Load(filepath.Join("..", "..", "examples", "agents.json"))
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	planning := planningRecord{
		Version: 1, RunID: "run-head", ConfigPath: "agents.json", MachinePath: "machine.json",
		Cwd: worktree, StateRoot: stateRoot, SassabyRoot: t.TempDir(),
		IssueRef: "owner/project#1", PlannerAgent: "route-planner", Preflight: &summary,
	}
	initialPlanning, err := json.MarshalIndent(planning, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	initialPlanning = append(initialPlanning, '\n')
	if err := os.WriteFile(filepath.Join(runDir, "planning.json"), initialPlanning, 0o600); err != nil {
		t.Fatal(err)
	}
	writeHeadTestInputs(t, runDir, preparation.Bytes, initialPlanning)

	if err := os.WriteFile(filepath.Join(worktree, "change.txt"), []byte("candidate\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runHeadGit(t, worktree, "add", "change.txt")
	runHeadGit(t, worktree, "-c", "user.email=fixture@example.invalid", "-c", "user.name=Fixture", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "candidate")
	h2 := runHeadGit(t, worktree, "rev-parse", "HEAD")
	m := headTestMachine(t, true)
	journal, err := OpenJournal(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	if err := journal.Append(Entry{
		RunID: "run-head", StepID: "implementing-1", State: "implementing", Agent: "implementer",
		Outcome: "completed", WorktreeHead: &WorktreeHeadRecord{Before: h1, After: h2},
	}); err != nil {
		t.Fatal(err)
	}
	refreshed, err := reconcilePreparationHead(context.Background(), runDir, &planning, configuration, m, Options{}, journal, time.Now)
	if err != nil || !refreshed {
		t.Fatalf("reconcile = %t, %v", refreshed, err)
	}
	if planning.Preflight == nil || planning.Preflight.Head != h2 {
		t.Fatalf("refreshed summary = %+v", planning.Preflight)
	}
	reloaded, err := loadPlanning(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Preflight == nil || reloaded.Preflight.Head != h2 {
		t.Fatalf("planning.json head = %+v", reloaded.Preflight)
	}
	rawInputs, err := os.ReadFile(filepath.Join(runDir, "inputs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifestData manifest
	if err := json.Unmarshal(rawInputs, &manifestData); err != nil {
		t.Fatal(err)
	}
	prepDigest := digestBytesOf(mustRead(t, filepath.Join(runDir, recordPath)))
	planningDigest := digestBytesOf(mustRead(t, filepath.Join(runDir, "planning.json")))
	for _, input := range manifestData.Inputs {
		switch input.Name {
		case "preparation.json":
			if input.SHA256 != prepDigest {
				t.Fatalf("preparation manifest digest = %s, want %s", input.SHA256, prepDigest)
			}
		case "planning.json":
			if input.SHA256 != planningDigest {
				t.Fatalf("planning manifest digest = %s, want %s", input.SHA256, planningDigest)
			}
		}
	}
	entries := journal.Entries()
	last := entries[len(entries)-1]
	if last.Outcome != "preparation.refreshed" || last.WorktreeHead == nil || last.WorktreeHead.Before != h1 || last.WorktreeHead.After != h2 {
		t.Fatalf("refresh journal row = %+v", last)
	}
	frozen, err := readFrozenPreflight(runDir, *planning.Preflight)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := preflight.Verify(context.Background(), *planning.Preflight, frozen, executionPreflightOptions(planning, Options{}, runDir)); err != nil {
		t.Fatalf("Verify after refresh: %v", err)
	}
	// An external HEAD move without a journaled declared transition must not
	// refresh, so the frozen record still refuses with P3.
	if err := os.WriteFile(filepath.Join(worktree, "unexpected.txt"), []byte("drift\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runHeadGit(t, worktree, "add", "unexpected.txt")
	runHeadGit(t, worktree, "-c", "user.email=fixture@example.invalid", "-c", "user.name=Fixture", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "drift")
	drifted, err := reconcilePreparationHead(context.Background(), runDir, &planning, configuration, m, Options{}, journal, time.Now)
	if err != nil || drifted {
		t.Fatalf("unexpected drift reconciled = %t, %v", drifted, err)
	}
	frozen, err = readFrozenPreflight(runDir, *planning.Preflight)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := preflight.Verify(context.Background(), *planning.Preflight, frozen, executionPreflightOptions(planning, Options{}, runDir)); err == nil {
		t.Fatal("Verify accepted an unproven worktree HEAD change")
	}
}

func TestDecisionRecordIsScopedToItsRunAndState(t *testing.T) {
	one := planningRecord{RunID: "run-1", StateDir: t.TempDir()}
	two := planningRecord{RunID: "run-2", StateDir: one.StateDir}
	firstPath := decisionRecordPath(one)
	secondPath := decisionRecordPath(two)
	if firstPath == secondPath || !strings.Contains(firstPath, "run-1") || !strings.Contains(secondPath, "run-2") {
		t.Fatalf("decision paths = %q, %q; want run-scoped distinct paths", firstPath, secondPath)
	}
	decision := &DecisionRecord{V: 1, Decision: "answer", State: "selected", Question: "Which?", Answer: "A"}
	if got := decisionSection(decision, "implemented"); got != "" {
		t.Fatalf("decision leaked into another state: %q", got)
	}
	if got := decisionSection(decision, "selected"); !strings.Contains(got, "## Authorised decision") {
		t.Fatalf("decision missing from its state: %q", got)
	}
}

func writeHeadTestInputs(t *testing.T, runDir string, preparationBytes, planningBytes []byte) {
	t.Helper()
	data := manifest{Inputs: []inputRecord{
		{Name: "preparation.json", Path: "inputs/preparation.json", SHA256: digestBytesOf(preparationBytes), Bytes: int64(len(preparationBytes))},
		{Name: "planning.json", Path: "planning.json", SHA256: digestBytesOf(planningBytes), Bytes: int64(len(planningBytes))},
	}}
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "inputs.json"), append(encoded, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runHeadGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = dir
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func buildWorktreeHeadFakePuku(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "puku")
	command := exec.Command("go", "build", "-o", path, "./internal/preflight/testdata/fakepuku")
	command.Dir = "../.."
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build fake puku: %v: %s", err, output)
	}
	return path
}
