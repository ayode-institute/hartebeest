// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type planCheckGateFixture struct {
	*runFixture
	replies []string
	mode    string
	calls   string
}

func TestPlanCheckGateJournalsThePassArtifact(t *testing.T) {
	fixture := newPlanCheckGateFixture(t, 1, true, "pass")
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err != nil || outcome.Terminal != "closed" {
		t.Fatalf("Run = %+v, %v; want a completed route", outcome, err)
	}
	entry := planCheckGateEntry(t, outcome.RunDir, "selected-1", "completed")
	path := fixture.resultPath(1)
	requirePlanCheckGateRecord(t, entry, path, "pass", 0)
	if got := fixture.callCount(t); got != 1 {
		t.Fatalf("checker calls = %d, want 1", got)
	}
	for _, candidate := range planCheckGateEntries(t, outcome.RunDir) {
		if candidate.StepID != "selected-1" && candidate.PlanCheck != nil {
			t.Fatalf("ungated visit %s has a plan-check record: %+v", candidate.StepID, candidate.PlanCheck)
		}
	}
}

func TestPlanCheckGateJournalsTheRefusalArtifact(t *testing.T) {
	fixture := newPlanCheckGateFixture(t, 1, true, "refuse")
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err == nil || outcome.Stopped != "selected-1" {
		t.Fatalf("Run = %+v, %v; want selected-1 to stop", outcome, err)
	}
	entry := planCheckGateEntry(t, outcome.RunDir, "selected-1", "stopped")
	path := fixture.resultPath(1)
	requirePlanCheckGateRecord(t, entry, path, "refuse", 45)
	if len(entry.Decision) > 4096 || len(entry.Reason) > 4096 {
		t.Fatalf("the journal refusal is not bounded: decision=%d reason=%d", len(entry.Decision), len(entry.Reason))
	}
	artifact := mustRead(t, path)
	if len(artifact) <= 4096 {
		t.Fatalf("refusal artifact is only %d bytes; the full findings fixture must exceed 4096", len(artifact))
	}
	const findingDetail = "finding-44-private-detail"
	if !strings.Contains(string(artifact), findingDetail) {
		t.Fatal("the authoritative artifact lost the complete findings")
	}
	journal := string(mustRead(t, filepath.Join(outcome.RunDir, "journal.jsonl")))
	if strings.Contains(journal, findingDetail) || strings.Contains(journal, "private-detail-") {
		t.Fatal("the bounded journal embedded full plan-check findings")
	}
	if got := fixture.callCount(t); got != 1 {
		t.Fatalf("checker calls = %d, want 1", got)
	}
}

func TestPlanCheckGateAbsentChecker(t *testing.T) {
	fixture := newPlanCheckGateFixture(t, 1, false, "pass")
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err != nil || outcome.Terminal != "closed" {
		t.Fatalf("an absent checker stopped the route: %+v, %v", outcome, err)
	}
	entry := planCheckGateEntry(t, outcome.RunDir, "selected-1", "completed")
	if entry.PlanCheck != nil {
		t.Fatalf("an absent checker produced a journal record: %+v", entry.PlanCheck)
	}
	if got := fixture.callCount(t); got != 0 {
		t.Fatalf("an absent checker ran %d times", got)
	}
}

func TestPlanCheckGateUnsupportedChecker(t *testing.T) {
	fixture := newPlanCheckGateFixture(t, 1, true, "unsupported")
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err == nil || outcome.Stopped != "selected-1" {
		t.Fatalf("Run = %+v, %v; want selected-1 to stop", outcome, err)
	}
	for _, want := range []string{"plan-check.result.v1", "--result"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("compatibility refusal %q does not contain %q", err, want)
		}
	}
	entry := planCheckGateEntry(t, outcome.RunDir, "selected-1", "stopped")
	path := fixture.resultPath(1)
	requirePlanCheckGateRecord(t, entry, path, "unsupported", 1)
	artifact := mustRead(t, path)
	if len(artifact) >= 8192 {
		t.Fatalf("gate refusal artifact is %d bytes; want fewer than 8192", len(artifact))
	}
	var result struct {
		Status   string `json:"status"`
		Findings []struct {
			ID     string `json:"id"`
			Detail string `json:"detail"`
		} `json:"findings"`
		Counts struct {
			Total int `json:"total"`
		} `json:"counts"`
		Gate struct {
			Kind   string `json:"kind"`
			Status string `json:"status"`
			Detail string `json:"detail"`
		} `json:"gate"`
	}
	if err := json.Unmarshal(artifact, &result); err != nil {
		t.Fatal(err)
	}
	if result.Status != "unsupported" || result.Counts.Total != 1 || len(result.Findings) != 1 ||
		result.Findings[0].ID != "plan-check-unsupported" || result.Gate.Kind != "plan-check-gate-refusal" ||
		result.Gate.Status != "unsupported" || result.Findings[0].Detail != result.Gate.Detail || len(result.Gate.Detail) > 2000 {
		t.Fatalf("gate refusal artifact = %+v; want one bounded unsupported finding", result)
	}
	for _, want := range []string{"plan-check.result.v1", "--result"} {
		if !strings.Contains(result.Gate.Detail, want) {
			t.Fatalf("artifact compatibility detail %q does not contain %q", result.Gate.Detail, want)
		}
	}
	if got := fixture.callCount(t); got != 1 {
		t.Fatalf("checker calls = %d, want 1", got)
	}
}

func TestPlanCheckGateResumePreservesTheVisitArtifact(t *testing.T) {
	fixture := newPlanCheckGateFixture(t, 2, true, "refuse")
	checkerDigest, _, err := fileDigest(filepath.Join(fixture.target, "utility-scripts", "plan-check.sh"))
	if err != nil {
		t.Fatal(err)
	}
	first, err := Run(context.Background(), fixture.options(fixture.planning))
	if err == nil || first.Stopped != "selected-1" {
		t.Fatalf("first Run = %+v, %v; want selected-1 to stop", first, err)
	}
	firstPath := fixture.resultPath(1)
	firstDigest, _, err := fileDigest(firstPath)
	if err != nil {
		t.Fatal(err)
	}
	requirePlanCheckGateRecord(t, planCheckGateEntry(t, first.RunDir, "selected-1", "stopped"), firstPath, "refuse", 45)

	fixture.setMode(t, "pass")
	resumed, err := Run(context.Background(), fixture.options(first.RoutePath))
	if err != nil || resumed.Terminal != "closed" {
		t.Fatalf("resume = %+v, %v; want selected-2 to pass and the route to complete", resumed, err)
	}
	if got, _, digestErr := fileDigest(firstPath); digestErr != nil || got != firstDigest {
		t.Fatalf("selected-1 artifact changed on resume: digest=%q, %v; want %q", got, digestErr, firstDigest)
	}
	secondPath := fixture.resultPath(2)
	requirePlanCheckGateRecord(t, planCheckGateEntry(t, resumed.RunDir, "selected-2", "completed"), secondPath, "pass", 0)
	if got := fixture.callCount(t); got != 2 {
		t.Fatalf("checker calls after two visits = %d, want 2", got)
	}
	if got, _, digestErr := fileDigest(filepath.Join(fixture.target, "utility-scripts", "plan-check.sh")); digestErr != nil || got != checkerDigest {
		t.Fatalf("checker source changed when its mode changed: digest=%q, %v; want %q", got, digestErr, checkerDigest)
	}
	entriesBeforeReplay := len(planCheckGateEntries(t, resumed.RunDir))

	replayed, err := Run(context.Background(), fixture.options(resumed.RoutePath))
	if err != nil || replayed.Stopped != "" {
		t.Fatalf("final replay = %+v, %v", replayed, err)
	}
	for _, step := range replayed.Steps {
		if step.Status != "skipped" {
			t.Fatalf("final replay repeated %s: %+v", step.StepID, step)
		}
	}
	if got := fixture.callCount(t); got != 2 {
		t.Fatalf("final replay ran the checker; calls = %d, want 2", got)
	}
	if got := len(planCheckGateEntries(t, replayed.RunDir)); got != entriesBeforeReplay {
		t.Fatalf("final replay appended journal entries: got %d, want %d", got, entriesBeforeReplay)
	}
}

func TestPlanCheckGateRunsOncePerVisit(t *testing.T) {
	fixture := newPlanCheckGateFixture(t, 1, true, "pass")
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err != nil {
		t.Fatal(err)
	}
	path := fixture.resultPath(1)
	digest, _, err := fileDigest(path)
	if err != nil {
		t.Fatal(err)
	}
	// Even changing the external verdict cannot invalidate or rerun a completed
	// visit. Replay uses its completed journal row, not a new checker decision.
	fixture.setMode(t, "refuse")
	resumed, err := Run(context.Background(), fixture.options(outcome.RoutePath))
	if err != nil || resumed.Stopped != "" {
		t.Fatalf("resume = %+v, %v", resumed, err)
	}
	if got := fixture.callCount(t); got != 1 {
		t.Fatalf("checker calls for one visit and its replay = %d, want 1", got)
	}
	if got, _, digestErr := fileDigest(path); digestErr != nil || got != digest {
		t.Fatalf("the completed visit artifact changed: digest=%q, %v; want %q", got, digestErr, digest)
	}
}

func TestPlanCheckGateAdvisoryLogsAreNotAuthority(t *testing.T) {
	fixture := newPlanCheckGateFixture(t, 1, true, "refuse")
	for _, name := range []string{"plan-check.log", "events.log"} {
		if err := os.WriteFile(filepath.Join(fixture.runDir(), "steps", "selected-1", name), []byte("PLAN CHECK PASS\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err == nil || outcome.Stopped != "selected-1" {
		t.Fatalf("advisory PASS logs overrode the refuse artifact: %+v, %v", outcome, err)
	}
	entry := planCheckGateEntry(t, outcome.RunDir, "selected-1", "stopped")
	requirePlanCheckGateRecord(t, entry, fixture.resultPath(1), "refuse", 45)
}

func newPlanCheckGateFixture(t *testing.T, selectedVisits int, checker bool, mode string) *planCheckGateFixture {
	t.Helper()
	replies := make([]string, selectedVisits+2)
	fixture := &planCheckGateFixture{
		replies: replies,
		mode:    filepath.Join(t.TempDir(), "mode"),
		calls:   filepath.Join(t.TempDir(), "calls"),
	}
	fixture.runFixture = newFixtureWithMachine(t, replies, "", planCheckGateMachine(t))
	fixture.setMode(t, mode)

	// The base fixture only needs a .git entry for checkout-present. This gate
	// also binds the real worktree HEAD, so replace that placeholder with a real
	// repository and one identity-scoped empty commit.
	if err := os.RemoveAll(filepath.Join(fixture.target, ".git")); err != nil {
		t.Fatal(err)
	}
	runPlanCheckGateGit(t, fixture.target, "init", "-q")
	runPlanCheckGateGit(t, fixture.target,
		"-c", "user.email=fixture@example.invalid", "-c", "user.name=Fixture",
		"commit", "--allow-empty", "-qm", "fixture")
	if checker {
		installPlanCheckGateChecker(t, fixture)
	}

	for visit := 1; visit <= selectedVisits; visit++ {
		directory := filepath.Join(fixture.runDir(), "steps", fmt.Sprintf("selected-%d", visit))
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
		plan := filepath.Join(directory, "plan.accepted")
		if err := os.WriteFile(plan, []byte("{\"outcome\":\"selected\"}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, "plan.md"), []byte("# Accepted fixture plan\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		replies[visit-1] = evidenceReply(fmt.Sprintf("selected-%d", visit), "plan.accepted", plan)
	}
	replies[selectedVisits] = evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json")
	replies[selectedVisits+1] = evidenceReply("closed-1", "route.closed", "artifact-closed.json")
	freezeWorkflowStateDir(t, fixture.runFixture)
	return fixture
}

func planCheckGateMachine(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "examples", "machine.json"))
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	states := document["states"].(map[string]any)
	selected := states["selected"].(map[string]any)
	selected["exit"] = []any{"plan.accepted"}
	next := selected["next"].([]any)
	implemented := next[0].(map[string]any)
	implemented["when"] = []any{map[string]any{
		"evidence": "plan.accepted",
		"field":    "outcome",
		"equals":   "selected",
	}}
	requires := implemented["requires"].([]any)
	implemented["requires"] = append(requires, map[string]any{
		"condition": "implementer:plan-check",
		"check":     "plan-check",
	})
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func installPlanCheckGateChecker(t *testing.T, fixture *planCheckGateFixture) {
	t.Helper()
	path := filepath.Join(fixture.target, "utility-scripts", "plan-check.sh")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	const findingPadding = "complete private finding detail complete private finding detail complete private finding detail complete private finding detail"
	body := `#!/bin/bash
set -eu
printf 'call\n' >> ` + shellQuoteForPlanCheckGate(fixture.calls) + `
mode="$(cat ` + shellQuoteForPlanCheckGate(fixture.mode) + `)"
if [ "${1-}" != "--result" ]; then
  echo 'PLAN CHECK PASS'
  exit 0
fi
if [ "$mode" = "unsupported" ]; then
  echo 'PLAN CHECK PASS'
  exit 0
fi
result="$2"
plan="$3"
narrative="$(dirname "$plan")/plan.md"
plan_sha256="$(sha256sum "$plan")"
plan_sha256="${plan_sha256%% *}"
narrative_sha256="$(sha256sum "$narrative")"
narrative_sha256="${narrative_sha256%% *}"
checker_sha256="$(sha256sum "$0")"
checker_sha256="${checker_sha256%% *}"
head_commit="$(git -C "$PWD" rev-parse HEAD)"
{
  printf '{"version":1,"status":"%s","truncated":false,"findings":[' "$mode"
  total=0
  if [ "$mode" = "refuse" ]; then
    index=0
    while [ "$index" -lt 45 ]; do
      if [ "$index" -gt 0 ]; then
        printf ','
      fi
      printf '{"id":"finding-%02d","detail":"finding-%02d-private-detail-` + findingPadding + `"}' "$index" "$index"
      total=$((total + 1))
      index=$((index + 1))
    done
  fi
  printf '],"counts":{"total":%d},"planAccepted":{"path":"%s","sha256":"%s"},"narrative":{"path":"%s","sha256":"%s"},"checker":{"path":"%s","sha256":"%s"},"headCommit":"%s","cwd":"%s"}\n' \
    "$total" "$plan" "$plan_sha256" "$narrative" "$narrative_sha256" "$0" "$checker_sha256" "$head_commit" "$PWD"
} > "$result"
echo 'PLAN CHECK PASS'
if [ "$mode" = "refuse" ]; then
  exit 1
fi
`
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
}

func runPlanCheckGateGit(t *testing.T, directory string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", directory}, args...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
}

func shellQuoteForPlanCheckGate(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func (f *planCheckGateFixture) runDir() string {
	return filepath.Dir(f.planning)
}

func (f *planCheckGateFixture) resultPath(visit int) string {
	return filepath.Join(f.runDir(), "steps", fmt.Sprintf("selected-%d", visit), "plan-check.result.json")
}

func (f *planCheckGateFixture) setMode(t *testing.T, mode string) {
	t.Helper()
	if err := os.WriteFile(f.mode, []byte(mode+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *planCheckGateFixture) callCount(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile(f.calls)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "call\n")
}

func planCheckGateEntries(t *testing.T, runDir string) []Entry {
	t.Helper()
	journal, err := OpenJournalRead(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	return journal.Entries()
}

func planCheckGateEntry(t *testing.T, runDir, stepID, outcome string) Entry {
	t.Helper()
	for _, entry := range planCheckGateEntries(t, runDir) {
		if entry.StepID == stepID && entry.Outcome == outcome {
			return entry
		}
	}
	t.Fatalf("journal has no %s entry for %s", outcome, stepID)
	return Entry{}
}

func requirePlanCheckGateRecord(t *testing.T, entry Entry, path, status string, findings int) {
	t.Helper()
	record := entry.PlanCheck
	if record == nil {
		t.Fatalf("%s has no plan-check journal record", entry.StepID)
	}
	if record.Artifact != path || record.Status != status || record.Findings != findings {
		t.Fatalf("planCheck = %+v; want artifact=%s status=%s findings=%d", record, path, status, findings)
	}
	digest, _, err := fileDigest(path)
	if err != nil {
		t.Fatal(err)
	}
	if record.SHA256 != digest {
		t.Fatalf("planCheck.sha256 = %q, fileDigest = %q", record.SHA256, digest)
	}
}
