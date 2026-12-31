// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/planner"
	"github.com/ayode-institute/hartebeest/internal/registrylink"
	"github.com/ayode-institute/hartebeest/internal/route"
)

func TestRunCompletesEveryStepAndResumesWithoutRepeating(t *testing.T) {
	fixture := newFixture(t, []string{evidenceReply("selected-1", "work.selected", "artifact-selected.json"), evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"), evidenceReply("closed-1", "route.closed", "artifact-closed.json")})
	freezeWorkflowStateDir(t, fixture)
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Stopped != "" || len(outcome.Steps) != 3 {
		t.Fatalf("outcome: %+v", outcome)
	}
	for _, step := range outcome.Steps {
		if step.Status != "completed" || len(step.Evidence) != 1 || step.Evidence[0].SHA256 == "" {
			t.Fatalf("step %s: %+v", step.StepID, step)
		}
	}
	journal, err := OpenJournal(filepath.Join(outcome.RunDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if completedEntries(journal.Entries()) != 3 {
		t.Fatalf("journal: %d completed", completedEntries(journal.Entries()))
	}
	if len(journal.Entries()) != 5 {
		t.Fatalf("journal should record each routing decision too: %d entries", len(journal.Entries()))
	}
	if workflow, err := readWorkflowRecord(planningFromFixture(t, fixture)); err != nil || workflow == nil || workflow.Status != StatusTerminal || workflow.Terminal == nil || workflow.Terminal.Outcome != OutcomeDelivered {
		t.Fatalf("workflow = %+v %v, want completed", workflow, err)
	}
	// The writer lock is held for the process's lifetime, so a test that reads the
	// journal through the writer path must release it before resuming: otherwise
	// the resume refuses its own run, and whether it does depends on when the GC
	// finalizer happens to close the descriptor. That was a real flake (3 of 6).
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	report, err := Status(outcome.RunDir)
	if err != nil || len(report.Route.Steps) != 4 || len(report.Entries) != 5 {
		t.Fatalf("status: %+v %v", report, err)
	}
	resumed, err := Run(context.Background(), fixture.options(outcome.RoutePath))
	if err != nil {
		t.Fatal(err)
	}
	if len(resumed.Steps) != 3 {
		t.Fatalf("resume steps: %+v", resumed.Steps)
	}
	for _, step := range resumed.Steps {
		if step.Status != "skipped" {
			t.Fatalf("resume repeated %s: %s", step.StepID, step.Status)
		}
	}
	journal, err = OpenJournal(filepath.Join(resumed.RunDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if len(journal.Entries()) != 5 {
		t.Fatalf("resume appended: %d", len(journal.Entries()))
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
}

// A route is a graph: an implementation that answers "retry" sends the walk back
// to selection, which is a second visit to a state that already ran, with its own
// instance and its own evidence.
// The revision bound is a backstop: an exhausted loop leaves for the declared
// terminal, so the run ends in a terminal with a reason instead of halting.
func TestAdvanceSendsAnExhaustedLoopToTheDeclaredHoldingState(t *testing.T) {
	m, err := machine.Parse([]byte(`{"version":2,"id":"loop","start":"a",
      "states":{
        "a":{"agents":["r"],"next":["b"],"exit":["e"]},
        "b":{"agents":["r"],"next":["hold","done"],"exit":["f"]},
        "hold":{"agents":["r"],"next":["done"],"exit":["g"]},
        "done":{"agents":["r"],"next":[],"exit":["h"]}},
      "terminalStates":["done"],"holdingStates":["hold"],"maxVisits":3,"onExhausted":"hold"}`))
	if err != nil {
		t.Fatalf("machine: %v", err)
	}
	position := newWalk()
	position.visits["b"] = 3
	if _, next, err := advance(m, position, "a", nil); err != nil || next != "hold" {
		t.Fatalf("next = %q, %v; want hold", next, err)
	}
}

// Without a declared exhaustion terminal the bound still only stops the walk;
// it never silently takes a different edge.
func TestAdvanceLeavesTheEdgeAloneWithoutAnExhaustionTerminal(t *testing.T) {
	m, err := machine.Parse([]byte(`{"version":2,"id":"loop","start":"a",
      "states":{
        "a":{"agents":["r"],"next":["b"],"exit":["e"]},
        "b":{"agents":["r"],"next":[],"exit":["f"]}},
      "terminalStates":["b"],"maxVisits":3}`))
	if err != nil {
		t.Fatalf("machine: %v", err)
	}
	position := newWalk()
	position.visits["b"] = 3
	if _, next, err := advance(m, position, "a", nil); err != nil || next != "b" {
		t.Fatalf("next = %q, %v; want b", next, err)
	}
}

func TestRunFollowsAnEdgeBackAndForwardsAgain(t *testing.T) {
	fixture := newFixture(t, []string{
		evidenceReply("selected-1", "work.selected", "loop-selected-1.json"),
		evidenceReply("implemented-1", "change.checkpointed", "loop-implemented-1.json"),
		evidenceReply("selected-2", "work.selected", "loop-selected-2.json"),
		evidenceReply("disposition-1", "work.disposition", "loop-disposition-1.json"),
		evidenceReply("closed-1", "route.closed", "loop-closed-1.json"),
	})
	for name, body := range map[string]string{
		"loop-selected-1.json":    `{"outcome":"selected"}`,
		"loop-implemented-1.json": `{"outcome":"retry"}`,
		"loop-selected-2.json":    `{"outcome":"rejected"}`,
		"loop-disposition-1.json": `{"outcome":"close"}`,
		"loop-closed-1.json":      `{"outcome":"delivered","delivered":true}`,
	} {
		if err := os.WriteFile(filepath.Join(fixture.target, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	freezeWorkflowStateDir(t, fixture)
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.Terminal != "closed" {
		t.Fatalf("terminal = %q; want closed", outcome.Terminal)
	}
	got := make([]string, 0, len(outcome.Steps))
	for _, step := range outcome.Steps {
		got = append(got, step.StepID+"->"+step.To)
	}
	want := []string{"selected-1->implemented", "implemented-1->selected", "selected-2->disposition", "disposition-1->closed", "closed-1->"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("walk = %v; want %v", got, want)
	}
	planning, err := loadPlanning(outcome.RunDir)
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := readWorkflowRecord(planning)
	if err != nil || workflow == nil || workflow.Status != StatusTerminal || workflow.Terminal == nil || workflow.Terminal.Outcome != OutcomeDelivered {
		t.Fatalf("terminal workflow = %+v %v, want delivered", workflow, err)
	}
	journal, err := OpenJournal(filepath.Join(outcome.RunDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	var reasons []string
	for _, entry := range journal.Entries() {
		if entry.Outcome == "routed" {
			reasons = append(reasons, entry.FromState+"->"+entry.ToState+" ("+entry.Reason+")")
		}
	}
	if len(reasons) != 4 || !strings.Contains(reasons[1], "change.checkpointed.outcome equals \"retry\"") ||
		!strings.Contains(reasons[2], "work.selected.outcome equals \"rejected\"") ||
		!strings.Contains(reasons[3], "work.disposition.outcome equals \"close\"") {
		t.Fatalf("routing records = %v", reasons)
	}
}

// A downstream phase receives its predecessor's brief, and the prompt no longer
// hands it the run's bookkeeping directory to explore.
func TestRunDeliversTheBriefToTheNextStep(t *testing.T) {
	fixture := newFixture(t, []string{
		handoffReply("selected-1", "work.selected", "artifact-selected.json",
			`{"to":"implemented","for":"implementer","summary":"The work is selected; implement it.","must":["leave a checkpoint commit"],"mustNot":["reopen the selection"]}`),
		handoffReply("implemented-1", "change.checkpointed", "artifact-implemented.json",
			`{"to":"closed","for":"router","summary":"Implemented and checkpointed.","read":[{"artifact":"artifact-implemented.json","why":"the checkpoint","range":"1-1"}]}`),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	})
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	implemented := mustRead(t, filepath.Join(outcome.RunDir, "steps", "implemented-1", "prompt.txt"))
	if !strings.Contains(string(implemented), "## Brief from the previous phase") {
		t.Fatal("the next step did not receive the brief")
	}
	for _, want := range []string{"The work is selected; implement it.", "- leave a checkpoint commit", "- reopen the selection"} {
		if !strings.Contains(string(implemented), want) {
			t.Fatalf("brief missing %q", want)
		}
	}
	if strings.Contains(string(implemented), "Run directory:") {
		t.Fatal("the prompt still hands the step the run's bookkeeping directory")
	}
	first := mustRead(t, filepath.Join(outcome.RunDir, "steps", "selected-1", "prompt.txt"))
	if !strings.Contains(string(first), "(agent: implementer)") {
		t.Fatal("the routing options do not print the agent a brief's `for` must name")
	}
	// The entry state is the phase chosen to read the background; no later phase
	// is handed the same text again.
	if !strings.Contains(string(first), "background-marker") {
		t.Fatal("the entry state did not receive the background")
	}
	if strings.Contains(string(implemented), "background-marker") {
		t.Fatal("a later phase was handed the background again")
	}
	if !strings.Contains(string(implemented), "facts-marker") {
		t.Fatal("a later phase did not receive the request facts")
	}
	// The substrate is stated so no phase searches for a tool this run lacks.
	if !strings.Contains(string(implemented), "no coordinator MCP server") ||
		!strings.Contains(string(implemented), "Supplied MCP tools") ||
		!strings.Contains(string(implemented), "curling the MCP endpoint") {
		t.Fatal("the prompt does not state what the run supplies")
	}
	allowlist := mustRead(t, filepath.Join(outcome.RunDir, "steps", "implemented-1", "mcp.allowlist.json"))
	var allowDocument struct {
		Version int    `json:"version"`
		Role    string `json:"role"`
		Allow   []any  `json:"allow"`
	}
	if err := json.Unmarshal(allowlist, &allowDocument); err != nil || allowDocument.Version != 1 ||
		allowDocument.Role != "implementer" || allowDocument.Allow == nil {
		t.Fatalf("step allowlist = %s, err=%v", allowlist, err)
	}
	launchDocument, err := os.ReadFile(filepath.Join(outcome.RunDir, "steps", "implemented-1", "launch.json"))
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Options map[string]any `json:"options"`
	}
	if err := json.Unmarshal(launchDocument, &envelope); err != nil {
		t.Fatal(err)
	}
	if got, _ := envelope.Options["mcp-allowlist"].(string); got != filepath.Join(outcome.RunDir, "steps", "implemented-1", "mcp.allowlist.json") {
		t.Fatalf("launch mcp-allowlist = %v", envelope.Options["mcp-allowlist"])
	}
	delivered := mustRead(t, filepath.Join(outcome.RunDir, "steps", "closed-1", "prompt.txt"))
	if !strings.Contains(string(delivered), "Implemented and checkpointed.") {
		t.Fatal("the second brief was not delivered")
	}
}

// The plan under review legitimately lives in a per-issue worktree the run was
// never told about, so a brief may name an absolute path — but it must exist.
// A bounded loop that reaches maxVisits leaves for the declared exhaustion
// terminal. The exiting node's brief addresses the edge its evidence selected,
// which the bound has closed; that is not a refusal, and the terminal's step is
// not handed a brief it was not written for.
func TestRunReachesTheExhaustionTerminalPastAClosedEdge(t *testing.T) {
	var document map[string]any
	if err := json.Unmarshal(mustRead(t, "../../examples/machine.json"), &document); err != nil {
		t.Fatal(err)
	}
	document["maxVisits"] = 2
	document["onExhausted"] = "disposition"
	bounded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	fixture := newFixtureWithMachine(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-retry.json"),
		evidenceReply("selected-2", "work.selected", "artifact-selected.json"),
		handoffReply("implemented-2", "change.checkpointed", "artifact-retry.json",
			`{"to":"selected","for":"router","summary":"Re-plan with the reviewer's findings."}`),
		evidenceReply("disposition-1", "work.disposition", "artifact-disposition.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}, "", string(bounded))
	for name, body := range map[string]string{
		"artifact-retry.json":       `{"outcome":"retry"}`,
		"artifact-disposition.json": `{"outcome":"close"}`,
		"artifact-closed.json":      `{"outcome":"delivered","delivered":true}`,
	} {
		if err := os.WriteFile(filepath.Join(fixture.target, name), []byte(body+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	leaf := writeLeafRecord(t, filepath.Dir(fixture.planning), fixture.registryRoot, "project", 1)
	outcome, runErr := Run(context.Background(), fixture.options(fixture.planning))
	if runErr != nil {
		t.Fatalf("the exhaustion terminal was refused: %v", runErr)
	}
	if outcome.Terminal != "closed" {
		t.Fatalf("terminal = %q, want closed", outcome.Terminal)
	}
	if _, linkErr := os.Readlink(filepath.Join(fixture.registryRoot, "_succeeded", filepath.Base(leaf))); linkErr != nil {
		t.Fatalf("a delivered terminal left no success link: %v", linkErr)
	}
	prompt := string(mustRead(t, filepath.Join(outcome.RunDir, "steps", "closed-1", "prompt.txt")))
	if strings.Contains(prompt, "Re-plan with the reviewer's findings.") || strings.Contains(prompt, "## Brief from the previous phase") {
		t.Fatal("the exhaustion terminal received the closed edge's brief")
	}
	// The completion keeps the brief as its own record.
	journal, journalErr := OpenJournalRead(filepath.Join(outcome.RunDir, "journal.jsonl"))
	if journalErr != nil {
		t.Fatal(journalErr)
	}
	briefed := false
	for _, entry := range journal.Entries() {
		if entry.StepID == "implemented-2" && entry.Outcome == "completed" && entry.Handoff != nil {
			briefed = true
		}
	}
	if !briefed {
		t.Fatal("the completion lost the brief it recorded")
	}
}

// A stop the bound causes is the machine's, not the work's: it must not spend
// the budget it reports, or every resume after the first digs the same hole
// deeper and the run can never be recovered.
func TestBudgetStopDoesNotSpendTheBudget(t *testing.T) {
	var document map[string]any
	if err := json.Unmarshal(mustRead(t, "../../examples/machine.json"), &document); err != nil {
		t.Fatal(err)
	}
	document["maxVisits"] = 1
	document["onExhausted"] = "disposition"
	bounded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	fixture := newFixtureWithMachine(t, []string{`{"version":1,"step":"selected-1","evidence":[]}`}, "", string(bounded))
	if outcome, runErr := Run(context.Background(), fixture.options(fixture.planning)); runErr == nil || outcome.Stopped != "selected-1" {
		t.Fatalf("the work stop was not recorded: %v", runErr)
	}
	for attempt := 0; attempt < 2; attempt++ {
		outcome, runErr := Run(context.Background(), fixture.options(fixture.planning))
		if runErr == nil || !strings.Contains(runErr.Error(), "has used 1 of its 1 visits") {
			t.Fatalf("resume %d: the exhausted budget did not stop: %v", attempt+1, runErr)
		}
		journal, journalErr := OpenJournalRead(filepath.Join(outcome.RunDir, "journal.jsonl"))
		if journalErr != nil {
			t.Fatal(journalErr)
		}
		entries := journal.Entries()
		last := entries[len(entries)-1]
		if last.Outcome != "stopped" || last.Failure != "infrastructure" {
			t.Fatalf("resume %d: a bound stop was charged to the work: %+v", attempt+1, last)
		}
	}
}

func TestHandoffAcceptsAnArtifactOutsideTheRunAndCheckout(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "plan.md")
	if err := os.WriteFile(outside, []byte("plan"), 0600); err != nil {
		t.Fatal(err)
	}
	document := fmt.Sprintf(`{"to":"plan-reviewed","for":"agent-plan-reviewer","summary":"s","read":[{"artifact":%q,"why":"the plan"}]}`, outside)
	handoff, err := parseHandoff([]byte(document), resolveInRoots(t.TempDir(), t.TempDir()))
	if err != nil {
		t.Fatalf("a worktree artifact was refused: %v", err)
	}
	if len(handoff.Read) != 1 || handoff.Read[0].Artifact != outside {
		t.Fatalf("artifact = %+v", handoff.Read)
	}
}

// A reference that cannot be read was ONCE a refusal, and this guard is kept — the
// rule changed, the property it protects did not. The evidence list is the step's
// proof and is still strict; a handoff reference is advice to the next phase, so an
// unreadable one is dropped rather than allowed to discard a finished review. What
// this asserts is that the brief never CARRIES a reference it cannot honour: a
// dropped reference disappears, it is not silently handed on.
func TestAHandoffReferenceThatCannotBeReadIsDropped(t *testing.T) {
	resolve := resolveInRoots(t.TempDir())
	for name, artifact := range map[string]string{
		"missing":   filepath.Join(t.TempDir(), "absent.md"),
		"directory": t.TempDir(),
	} {
		document := fmt.Sprintf(`{"to":"x","for":"y","summary":"s","read":[{"artifact":%q}],"doNotRead":[{"artifact":%q}]}`, artifact, artifact)
		handoff, err := parseHandoff([]byte(document), resolve)
		if err != nil {
			t.Fatalf("%s reference refused the handoff: %v", name, err)
		}
		if len(handoff.Read) != 0 || len(handoff.NotRead) != 0 {
			t.Fatalf("%s reference survived into the brief: %+v / %+v", name, handoff.Read, handoff.NotRead)
		}
	}
}

// A repeated artifact wastes the brief's budget but asserts nothing false, so it
// is normalised rather than refused.
func TestHandoffDeduplicatesRepeatedArtifacts(t *testing.T) {
	artifact := filepath.Join(t.TempDir(), "plan.md")
	if err := os.WriteFile(artifact, []byte("plan"), 0600); err != nil {
		t.Fatal(err)
	}
	document := fmt.Sprintf(`{"to":"plan-reviewed","for":"agent-plan-reviewer","summary":"s",`+
		`"read":[{"artifact":%q,"why":"first"},{"artifact":%q,"why":"again"}]}`, artifact, artifact)
	handoff, err := parseHandoff([]byte(document), resolveInRoots(t.TempDir()))
	if err != nil {
		t.Fatalf("a repeated artifact was refused: %v", err)
	}
	if len(handoff.Read) != 1 || handoff.Read[0].Why != "first" {
		t.Fatalf("read = %+v", handoff.Read)
	}
}

// The schema example is rendered from the validator's constants. It once said
// 1200 characters while the rule said 1000, and a live delivery step spent an
// hour re-checking its own brief against the two numbers.
func TestEvidenceSchemaStatesTheRealLimits(t *testing.T) {
	var builder strings.Builder
	renderEvidenceSchema(&builder, "s1", []string{"e"}, false)
	schema := builder.String()
	// The expectation is derived from the constant, because this test exists to
	// prove the schema and the validator agree — a literal here would have to be
	// edited in step with the rule, which is the failure it is meant to catch.
	if want := fmt.Sprintf("<=%d characters", maxHandoffSummary); !strings.Contains(schema, want) {
		t.Fatalf("schema does not state %q: %s", want, schema)
	}
	if want := fmt.Sprintf("each entry at most %d characters", maxHandoffEntryChars); !strings.Contains(schema, want) {
		t.Fatalf("schema does not state %q: %s", want, schema)
	}
	if want := fmt.Sprintf("at most %d entries", maxHandoffEntries); !strings.Contains(schema, want) {
		t.Fatalf("schema does not state %q: %s", want, schema)
	}
	if strings.Contains(schema, "1200") {
		t.Fatal("schema advertises a limit the validator does not enforce")
	}
}

// One journal has one writer: a second process appending would chain from a
// stale digest and break verification.
func TestJournalRefusesASecondWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	first, err := OpenJournal(path)
	if err != nil {
		t.Fatalf("first writer: %v", err)
	}
	defer first.Close()
	if _, err := OpenJournal(path); !errors.Is(err, ErrJournal) {
		t.Fatalf("second writer = %v; want a refusal", err)
	}
	if _, err := OpenJournalRead(path); err != nil {
		t.Fatalf("a read-only open must not take the writer lock: %v", err)
	}
}

// A machine that requires briefs refuses a non-terminal step that leaves none,
// and a terminal step is never asked for one.
func TestRequireBriefArms(t *testing.T) {
	if err := requireBrief(true, nil, false); err == nil {
		t.Fatal("a required brief was missing and nothing refused it")
	}
	if err := requireBrief(true, nil, true); err != nil {
		t.Fatalf("a terminal step was asked for a brief: %v", err)
	}
	if err := requireBrief(false, nil, false); err != nil {
		t.Fatalf("an optional brief was demanded: %v", err)
	}
	if err := requireBrief(true, &Handoff{To: "x", For: "y", Summary: "z"}, false); err != nil {
		t.Fatalf("a present brief was refused: %v", err)
	}
}

func TestRunRefusesABriefForAPhaseItDoesNotRouteTo(t *testing.T) {
	fixture := newFixture(t, []string{
		handoffReply("selected-1", "work.selected", "artifact-selected.json",
			`{"to":"closed","for":"router","summary":"addressed to a phase this evidence never reaches"}`),
	})
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err == nil || !strings.Contains(err.Error(), "handoff addresses") {
		t.Fatalf("a misaddressed brief was accepted: %v", err)
	}
	if outcome == nil || outcome.Stopped != "selected-1" {
		t.Fatalf("outcome: %+v", outcome)
	}
}

func TestRunRefusesABriefForAnAgentTheTargetDoesNotAdmit(t *testing.T) {
	fixture := newFixture(t, []string{
		handoffReply("selected-1", "work.selected", "artifact-selected.json",
			`{"to":"implemented","for":"router","summary":"addressed to an agent that does not act there"}`),
	})
	if _, err := Run(context.Background(), fixture.options(fixture.planning)); err == nil || !strings.Contains(err.Error(), "does not admit") {
		t.Fatalf("a brief for the wrong agent was accepted: %v", err)
	}
}

func TestRunRefusesABriefThatIsATranscript(t *testing.T) {
	fixture := newFixture(t, []string{
		handoffReply("selected-1", "work.selected", "artifact-selected.json",
			// Relative to the constant, not a literal: a fixed 1300 went vacuous the
			// moment the ceiling moved, and a test that cannot fail is not a test.
			`{"to":"implemented","for":"implementer","summary":"`+strings.Repeat("x", maxHandoffSummary+300)+`"}`),
	})
	if _, err := Run(context.Background(), fixture.options(fixture.planning)); err == nil || !strings.Contains(err.Error(), "summary must be") {
		t.Fatalf("an unbounded summary was accepted: %v", err)
	}
}

func TestRunRefusesABriefFromATerminalState(t *testing.T) {
	fixture := newFixture(t, []string{
		handoffReply("selected-1", "work.selected", "artifact-selected.json",
			`{"to":"implemented","for":"implementer","summary":"selected"}`),
		handoffReply("implemented-1", "change.checkpointed", "artifact-implemented.json",
			`{"to":"closed","for":"router","summary":"implemented"}`),
		handoffReply("closed-1", "route.closed", "artifact-closed.json",
			`{"to":"closed","for":"router","summary":"a terminal step owes nobody a brief"}`),
	})
	if _, err := Run(context.Background(), fixture.options(fixture.planning)); err == nil || !strings.Contains(err.Error(), "terminal state") {
		t.Fatalf("a terminal step's brief was accepted: %v", err)
	}
}

func TestRunStopsWhenEvidenceIsMissing(t *testing.T) {
	fixture := newFixture(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		`{"version":1,"step":"implemented-1","evidence":[]}`,
	})
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err == nil || !strings.Contains(err.Error(), "does not report required evidence") {
		t.Fatalf("missing evidence was accepted: %v", err)
	}
	if outcome == nil || outcome.Stopped != "implemented-1" {
		t.Fatalf("outcome: %+v", outcome)
	}
	journal, journalErr := OpenJournal(filepath.Join(outcome.RunDir, "journal.jsonl"))
	if journalErr != nil {
		t.Fatal(journalErr)
	}
	defer journal.Close()
	if completedEntries(journal.Entries()) != 1 {
		t.Fatalf("journal: %d completed", completedEntries(journal.Entries()))
	}
	entries := journal.Entries()
	if entries[len(entries)-1].Outcome != "stopped" {
		t.Fatalf("journal: %+v", entries)
	}
}

func TestParseEvidenceRefusesAnInventedName(t *testing.T) {
	object := []byte(`{"version":1,"step":"s1","evidence":[{"name":"a","artifact":"artifact-selected.json"},{"name":"b","artifact":"artifact-selected.json"}]}`)
	if _, _, err := parseEvidence(object, "s1", []string{"a"}, t.TempDir(), t.TempDir()); err == nil || !strings.Contains(err.Error(), "does not require") {
		t.Fatalf("an invented evidence name was accepted: %v", err)
	}
}

func TestRunStopsOnAnArtifactOutsideTheRoots(t *testing.T) {
	fixture := newFixture(t, []string{evidenceReply("selected-1", "work.selected", "/etc/hostname")})
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("an outside artifact was accepted: %v", err)
	}
	if outcome == nil || outcome.Stopped != "selected-1" {
		t.Fatalf("outcome: %+v", outcome)
	}
}

// The step that selected the issue completed, so the walk has already advanced
// when the next phase cannot be addressed. The stop names the phase that could
// not launch; naming the completed step would park the walk where the journal
// has left it and the next resume would refuse the record.
func TestRunNamesTheNextStepWhenTheSelectionCannotBeAddressed(t *testing.T) {
	fixture := newFixture(t, []string{evidenceReply("selected-1", "work.selected", "artifact-selected.json")})
	fixture.server.Close()
	runDir := filepath.Dir(fixture.planning)
	fixture.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		// The dispatcher's selection cannot be addressed: the planned step must
		// not launch.
		selection := filepath.Join(runDir, "steps", "selected-1", "issue.selected.json")
		if err := os.WriteFile(selection, []byte(`{"repository":"owner/project"}`), 0o600); err != nil {
			t.Errorf("write selection: %v", err)
		}
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"id": "msg_1", "type": "assistant", "text": evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
				"finish": "stop", "time": map[string]any{"completed": 1.0},
			}},
			"cursor": map[string]any{"next": nil},
		})
	}))
	t.Cleanup(fixture.server.Close)
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err == nil || !strings.Contains(err.Error(), "names no issue") {
		t.Fatalf("an unaddressable selection was accepted: %v", err)
	}
	if outcome.Stopped != "implemented-1" {
		t.Fatalf("stopped = %q, want implemented-1", outcome.Stopped)
	}
	journal, journalErr := OpenJournalRead(filepath.Join(runDir, "journal.jsonl"))
	if journalErr != nil {
		t.Fatal(journalErr)
	}
	entries := journal.Entries()
	last := entries[len(entries)-1]
	if last.Outcome != "stopped" || last.State != "implemented" || last.StepID != "implemented-1" {
		t.Fatalf("stop entry = %+v", last)
	}
}

func TestRunRefusesAChangedConfiguration(t *testing.T) {
	fixture := newFixture(t, []string{evidenceReply("selected-1", "work.selected", "artifact-selected.json")})
	route := fixture.planning
	if err := os.WriteFile(fixture.config, []byte(strings.Replace(string(mustRead(t, fixture.config)), `"route-planner"`, `"route-planner" `, 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(context.Background(), fixture.options(route)); err == nil || !strings.Contains(err.Error(), "changed since planning") {
		t.Fatalf("a changed configuration executed: %v", err)
	}
}

type runFixture struct {
	config       string
	machine      string
	target       string
	sassaby      string
	fake         string
	planning     string
	registryRoot string
	storageRoot  string
	server       *httptest.Server
}

func newFixture(t *testing.T, replies []string) *runFixture {
	return newFixtureWithMachine(t, replies, "", "")
}

// newFixtureWithLocks plans a route whose named steps declare leases.
func newFixtureWithLocks(t *testing.T, replies []string, locks map[string][]string) *runFixture {
	t.Helper()
	return newFixtureWithLockedSteps(t, replies, "", locks)
}

func newFixtureWithLockedSteps(t *testing.T, replies []string, storageRoot string, locks map[string][]string) *runFixture {
	t.Helper()
	root := t.TempDir()
	config := copyExamples(t, root)
	fixture := &runFixture{config: config, machine: filepath.Join(root, "machine.json"), target: t.TempDir(), sassaby: t.TempDir(), fake: fakeBinary(t), storageRoot: storageRoot}
	var calls atomic.Int64
	fixture.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		index := int(calls.Add(1)) - 1
		if index >= len(replies) {
			index = len(replies) - 1
		}
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"id": "msg_1", "type": "assistant", "text": replies[index], "finish": "stop",
				"time": map[string]any{"completed": 1.0},
			}},
			"cursor": map[string]any{"next": nil},
		})
	}))
	t.Cleanup(fixture.server.Close)
	for name, outcome := range map[string]string{
		"artifact-selected.json":    `{"outcome":"selected"}`,
		"artifact-implemented.json": `{"outcome":"complete"}`,
		"artifact-closed.json":      `{"outcome":"delivered","delivered":true}`,
	} {
		if err := os.WriteFile(filepath.Join(fixture.target, name), []byte(outcome+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(fixture.target, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	fixture.planning = planRouteWithLocks(t, fixture, locks)
	return fixture
}

// newFixtureWithSpans plans a route whose nodeLeases spans the given states. The
// config fixture declares the build key for the router and implementer.
func newFixtureWithSpans(t *testing.T, replies []string, spans []map[string]any) *runFixture {
	t.Helper()
	fixture := newFixtureWithLockedSteps(t, replies, "", nil)
	addAgentLeases(t, fixture.config, map[string][]string{
		"router":      {"build:global"},
		"implementer": {"build:global"},
	})
	fixture.planning = planRouteWithSpans(t, fixture, spans)
	return fixture
}

// addAgentLeases adds the leases allow-list to the named agents in a config
// fixture.
func addAgentLeases(t *testing.T, configPath string, leases map[string][]string) {
	t.Helper()
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	agents, ok := document["agents"].(map[string]any)
	if !ok {
		t.Fatal("config fixture has no agents object")
	}
	for agent, keys := range leases {
		entry, ok := agents[agent].(map[string]any)
		if !ok {
			t.Fatalf("config fixture has no agent %q", agent)
		}
		entry["leases"] = keys
	}
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, append(encoded, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newFixtureWithStorage(t *testing.T, replies []string, storageRoot string) *runFixture {
	return newFixtureWithMachine(t, replies, storageRoot, "")
}

// newFixtureWithMachine is newFixture with the example machine replaced before
// the route is planned, so a test can exercise a bound the example does not set.
func newFixtureWithMachine(t *testing.T, replies []string, storageRoot, machine string) *runFixture {
	t.Helper()
	return newFixtureWithPrepare(t, replies, storageRoot, machine, nil)
}

// newFixtureWithPrepare is the fixture seam for a test that must change the
// configuration before the route is planned. The plan records the config hash,
// so a change after planning is correctly refused by Run.
func newFixtureWithPrepare(t *testing.T, replies []string, storageRoot, machine string,
	prepare func(*testing.T, string, string)) *runFixture {
	t.Helper()
	root := t.TempDir()
	config := copyExamples(t, root)
	if prepare != nil {
		prepare(t, root, config)
	}
	fixture := &runFixture{config: config, machine: filepath.Join(root, "machine.json"), target: t.TempDir(), sassaby: t.TempDir(), fake: fakeBinary(t), storageRoot: storageRoot}
	if machine != "" {
		if err := os.WriteFile(fixture.machine, []byte(machine), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var calls atomic.Int64
	fixture.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		index := int(calls.Add(1)) - 1
		if index >= len(replies) {
			index = len(replies) - 1
		}
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"id": "msg_1", "type": "assistant", "text": replies[index], "finish": "stop",
				"time": map[string]any{"completed": 1.0},
			}},
			"cursor": map[string]any{"next": nil},
		})
	}))
	t.Cleanup(fixture.server.Close)
	for name, outcome := range map[string]string{
		"artifact-selected.json":    `{"outcome":"selected"}`,
		"artifact-implemented.json": `{"outcome":"complete"}`,
		"artifact-closed.json":      `{"outcome":"delivered","delivered":true}`,
	} {
		if err := os.WriteFile(filepath.Join(fixture.target, name), []byte(outcome+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(fixture.target, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	fixture.planning = planRoute(t, fixture)
	return fixture
}

func (f *runFixture) options(routePath string) Options {
	return Options{
		RoutePath:      routePath,
		AcceptEvidence: true,
		Klipspringer:   f.fake,
		Env:            []string{"FAKE_URL=" + f.server.URL, "FAKE_RUN_DIR=" + f.sassaby},
		ReadyTimeout:   5 * time.Second,
		IdleTimeout:    5 * time.Second,
		DisableNudge:   true,
	}
}

func planRoute(t *testing.T, fixture *runFixture) string {
	return planRouteWithLocks(t, fixture, nil)
}

// planRouteWithLocks plans with the named steps declaring leases.
func planRouteWithLocks(t *testing.T, fixture *runFixture, locks map[string][]string) string {
	t.Helper()
	return planRouteWithDocument(t, fixture, routeDocumentWithLocks(t, fixture.machine, locks))
}

// planRouteWithSpans plans with nodeLeases spans.
func planRouteWithSpans(t *testing.T, fixture *runFixture, spans []map[string]any) string {
	t.Helper()
	return planRouteWithDocument(t, fixture, routeDocumentWithSpans(t, fixture.machine, spans))
}

func planRouteWithDocument(t *testing.T, fixture *runFixture, document []byte) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"id": "msg_1", "type": "assistant", "text": string(document), "finish": "stop",
				"time": map[string]any{"completed": 1.0},
			}},
			"cursor": map[string]any{"next": nil},
		})
	}))
	defer server.Close()
	fixture.registryRoot = filepath.Join(t.TempDir(), "registry")
	outcome, err := planner.Plan(context.Background(), planner.Options{
		ConfigPath:    fixture.config,
		MachinePath:   fixture.machine,
		Cwd:           fixture.target,
		StateRoot:     t.TempDir(),
		SassabyRoot:   fixture.sassaby,
		StorageRoot:   fixture.storageRoot,
		RegistryRoot:  fixture.registryRoot,
		RegistryLeaf:  filepath.Join(t.TempDir(), "leaf"),
		IssueRef:      "owner/project#1",
		Prompt:        "Resolve the fixture",
		Context:       `{"background":"background-marker","facts":"facts-marker"}`,
		Klipspringer:  fixture.fake,
		Env:           []string{"FAKE_URL=" + server.URL, "FAKE_RUN_DIR=" + t.TempDir()},
		ReadyTimeout:  5 * time.Second,
		IdleTimeout:   5 * time.Second,
		SkipPreflight: true,
	})
	if err != nil || outcome.Refusal != nil {
		t.Fatalf("plan: %+v %v", outcome, err)
	}
	return outcome.RoutePath
}

func routeDocument(t *testing.T, machinePath string) []byte {
	return routeDocumentWithLocks(t, machinePath, nil)
}

// routeDocumentWithLocks is routeDocument with the named steps declaring leases.
func routeDocumentWithLocks(t *testing.T, machinePath string, locks map[string][]string) []byte {
	t.Helper()
	return routeDocumentWith(t, machinePath, locks, nil)
}

// routeDocumentWithSpans is routeDocument with nodeLeases spans.
func routeDocumentWithSpans(t *testing.T, machinePath string, spans []map[string]any) []byte {
	t.Helper()
	return routeDocumentWith(t, machinePath, nil, spans)
}

func routeDocumentWith(t *testing.T, machinePath string, locks map[string][]string, spans []map[string]any) []byte {
	t.Helper()
	document, err := machine.Load(machinePath)
	if err != nil {
		t.Fatal(err)
	}
	route := map[string]any{
		"version": 2,
		"prompt":  "Resolve the fixture",
		"machine": map[string]any{"id": document.ID, "version": document.Version, "sha256": document.Digest},
		"entry":   document.Start,
		"steps": func() map[string]any {
			steps := map[string]any{
				"selected":    map[string]any{"agent": "router", "objective": "Select the work"},
				"implemented": map[string]any{"agent": "implementer", "objective": "Implement the change"},
				"disposition": map[string]any{"agent": "router", "objective": "Decide how to proceed"},
				"closed":      map[string]any{"agent": "router", "objective": "Record completion"},
			}
			for state, keys := range locks {
				step, ok := steps[state].(map[string]any)
				if !ok {
					continue
				}
				step["locks"] = keys
			}
			return steps
		}(),
		"edges": []string{
			"selected->implemented", "selected->disposition",
			"implemented->closed", "implemented->selected",
			"disposition->selected", "disposition->implemented", "disposition->closed",
		},
		"terminal":  []string{"closed"},
		"rationale": "The selected outcome decides whether the change is implemented.",
	}
	if len(spans) > 0 {
		route["nodeLeases"] = spans
	}
	encoded, err := json.MarshalIndent(route, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

// completedEntries counts the journal's step completions, ignoring the routing
// records that document each decision.
func freezeWorkflowStateDir(t *testing.T, fixture *runFixture) planningRecord {
	t.Helper()
	runDir := filepath.Dir(fixture.planning)
	planning, err := loadPlanning(runDir)
	if err != nil {
		t.Fatal(err)
	}
	planning.StateDir = t.TempDir()
	encoded, err := json.Marshal(planning)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "planning.json"), append(encoded, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	return planning
}

func planningFromFixture(t *testing.T, fixture *runFixture) planningRecord {
	t.Helper()
	planning, err := loadPlanning(filepath.Dir(fixture.planning))
	if err != nil {
		t.Fatal(err)
	}
	return planning
}

func completedEntries(entries []Entry) int {
	count := 0
	for _, entry := range entries {
		if entry.Outcome == "completed" {
			count++
		}
	}
	return count
}

// handoffReply is one evidence object that also carries a brief for the phase
// its result routes to.
func handoffReply(step, required, artifact, handoff string) string {
	return fmt.Sprintf(`{"version":1,"step":%q,"evidence":[{"name":%q,"artifact":%q}],"handoff":%s}`,
		step, required, artifact, handoff)
}

func evidenceReply(step, required, artifact string) string {
	return fmt.Sprintf(`{"version":1,"step":%q,"evidence":[{"name":%q,"artifact":%q}]}`, step, required, artifact)
}

func copyExamples(t *testing.T, root string) string {
	t.Helper()
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"agents.json", "catalog.json", "machine.json"} {
		data, err := os.ReadFile(filepath.Join("../../examples", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := copyTree(t, "../../examples/roles", filepath.Join(root, "roles")); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, "agents.json")
}

func copyTree(t *testing.T, source, destination string) error {
	t.Helper()
	return filepath.Walk(source, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, relative)
		if info.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0600)
	})
}

func fakeBinary(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-klipspringer")
	command := exec.Command("go", "build", "-o", path, "../planner/testdata/fakeklipspringer")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build fake klipspringer: %v: %s", err, output)
	}
	return path
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Storage v2 end to end: the run lives under the issue's logs tree, each
// transition lands in the leaf's @state after its journal commit, the evidence
// and verdict are mirrored, and status reconciles a leaf that lost its rows.
func TestRunUnderStorageRootWritesStateMirrorsAndReconciles(t *testing.T) {
	fixture := newFixtureWithStorage(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}, t.TempDir())
	runDir := filepath.Dir(fixture.planning)
	leaf := writeLeafRecord(t, runDir, fixture.registryRoot, "project", 1)

	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.Terminal != "closed" {
		t.Fatalf("terminal = %q", outcome.Terminal)
	}
	rows, err := readStateRows(leaf)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d: %+v", len(rows), rows)
	}
	if rows[0].From != "selected" || rows[0].To != "implemented" || rows[0].Decision != "selected" {
		t.Fatalf("first row = %+v", rows[0])
	}
	if rows[1].From != "implemented" || rows[1].To != "closed" || rows[1].Decision != "complete" {
		t.Fatalf("second row = %+v", rows[1])
	}
	if !rows[2].Terminal || rows[2].From != "closed" || rows[2].To != "closed" {
		t.Fatalf("terminal row = %+v", rows[2])
	}
	for index, row := range rows {
		if row.Seq != int64(index+1) || row.Run == "" || row.Host == "" || row.Instance == "" || row.AgentRun == "" {
			t.Fatalf("row %d identity = %+v", index, row)
		}
	}
	issueDir := filepath.Join(fixture.storageRoot, "project", "1")
	runID := filepath.Base(runDir)
	for _, path := range []string{
		filepath.Join(issueDir, "plans", runID, "route.accepted.json"),
		filepath.Join(issueDir, "evidence", runID, "selected-1", "work.selected"),
		filepath.Join(issueDir, "evidence", runID, "verdict.json"),
		filepath.Join(issueDir, "state"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s is missing: %v", path, err)
		}
	}
	var verdict struct {
		Terminal bool   `json:"terminal"`
		State    string `json:"state"`
		Outcome  string `json:"outcome"`
	}
	raw, err := os.ReadFile(filepath.Join(issueDir, "evidence", runID, "verdict.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &verdict); err != nil {
		t.Fatal(err)
	}
	if !verdict.Terminal || verdict.State != "closed" || verdict.Outcome != "delivered" {
		t.Fatalf("verdict = %+v", verdict)
	}

	// The journal is authoritative: a leaf that lost its rows is repaired on
	// status, and a second status does not append them again.
	if err := os.Remove(filepath.Join(leaf, "@state")); err != nil {
		t.Fatal(err)
	}
	report, err := Status(runDir)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if report.State == nil || !report.State.Terminal || report.State.Step != "closed-1" {
		t.Fatalf("status state = %+v", report.State)
	}
	reconciled, err := readStateRows(leaf)
	if err != nil || len(reconciled) != 3 {
		t.Fatalf("reconciled rows = %d %v", len(reconciled), err)
	}
	if report.IssueDir != issueDir {
		t.Fatalf("status issue dir = %q, want %q", report.IssueDir, issueDir)
	}
}

// A stopped visit is a row of its own: from == to, outcome stopped, with the
// reason the harness recorded. The journal and @state therefore agree that the
// walk is parked on that state.
func TestRunWritesAStoppedStateRow(t *testing.T) {
	fixture := newFixture(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		`{"version":1,"step":"implemented-1","evidence":[]}`,
	})
	runDir := filepath.Dir(fixture.planning)
	leaf := writeLeafRecord(t, runDir, fixture.registryRoot, "project", 1)
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err == nil || outcome.Stopped != "implemented-1" {
		t.Fatalf("outcome = %+v err = %v", outcome, err)
	}
	rows, err := readStateRows(leaf)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d: %+v", len(rows), rows)
	}
	stopped := rows[1]
	if stopped.Outcome != "stopped" || stopped.From != "implemented" || stopped.To != "implemented" ||
		stopped.Reason == "" || stopped.Terminal {
		t.Fatalf("stopped row = %+v", stopped)
	}
	if rows[0].Outcome != "completed" || rows[0].To != "implemented" {
		t.Fatalf("the completion row = %+v", rows[0])
	}
	// The stop also parks the leaf in the suspension index, with a relative target.
	link := filepath.Join(fixture.registryRoot, "_attention", filepath.Base(leaf))
	target, linkErr := os.Readlink(link)
	if linkErr != nil {
		t.Fatalf("the stop left no attention link: %v", linkErr)
	}
	if filepath.IsAbs(target) {
		t.Fatalf("attention target is absolute: %q", target)
	}
	if resolved := filepath.Join(filepath.Dir(link), target); filepath.Clean(resolved) != filepath.Clean(leaf) {
		t.Fatalf("attention target = %q, want the leaf %q", resolved, leaf)
	}
	if _, liveErr := os.Lstat(filepath.Join(fixture.registryRoot, "_live", filepath.Base(leaf))); !os.IsNotExist(liveErr) {
		t.Fatalf("a stopped route kept its live link: %v", liveErr)
	}
}

// A route that reaches a completion leaves one success mark, not a suspension.
func TestRunMarksASucceededTerminal(t *testing.T) {
	fixture := newFixture(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	})
	runDir := filepath.Dir(fixture.planning)
	leaf := writeLeafRecord(t, runDir, fixture.registryRoot, "project", 1)
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err != nil || outcome.Terminal != "closed" {
		t.Fatalf("terminal = %q err = %v", outcome.Terminal, err)
	}
	if _, linkErr := os.Readlink(filepath.Join(fixture.registryRoot, "_succeeded", filepath.Base(leaf))); linkErr != nil {
		t.Fatalf("a completed route left no success link: %v", linkErr)
	}
	if _, linkErr := os.Lstat(filepath.Join(fixture.registryRoot, "_attention", filepath.Base(leaf))); !os.IsNotExist(linkErr) {
		t.Fatalf("a completed route is marked suspended: %v", linkErr)
	}
	if _, linkErr := os.Lstat(filepath.Join(fixture.registryRoot, "_live", filepath.Base(leaf))); !os.IsNotExist(linkErr) {
		t.Fatalf("a completed route kept its live link: %v", linkErr)
	}
}

// The finished indexes are enumeration: a leaf is in exactly one of them, a mark
// is a relative link named for the leaf, and clearing is idempotent.
func TestFinishedIndexesMarkOneBucketPerLeaf(t *testing.T) {
	root := t.TempDir()
	leaf := filepath.Join(root, "proj", "00", "00", "00", "01", "proj-00000001")
	if err := os.MkdirAll(leaf, 0o700); err != nil {
		t.Fatal(err)
	}
	planning := planningRecord{RegistryRoot: root}
	attention := filepath.Join(root, "_attention", "proj-00000001")
	succeeded := filepath.Join(root, "_succeeded", "proj-00000001")

	markSuspended(planning, leaf, registrylink.BucketAttention)
	if _, err := os.Readlink(attention); err != nil {
		t.Fatalf("no attention link: %v", err)
	}
	if _, err := os.Lstat(succeeded); !os.IsNotExist(err) {
		t.Fatalf("a suspended leaf is also in the succeeded index: %v", err)
	}

	markTerminal(planning, leaf, TerminalCompletion{Outcome: OutcomeDelivered, Delivered: true})
	if _, err := os.Lstat(attention); !os.IsNotExist(err) {
		t.Fatalf("the attention link survived completion: %v", err)
	}
	target, err := os.Readlink(succeeded)
	if err != nil {
		t.Fatalf("no success link: %v", err)
	}
	if filepath.IsAbs(target) {
		t.Fatalf("target is absolute: %q", target)
	}
	if resolved := filepath.Join(filepath.Dir(succeeded), target); filepath.Clean(resolved) != leaf {
		t.Fatalf("target = %q, want %q", resolved, leaf)
	}

	clearFinished(planning, leaf)
	if _, err := os.Lstat(succeeded); !os.IsNotExist(err) {
		t.Fatalf("clear left the success link: %v", err)
	}
	clearFinished(planning, leaf)
}

// A refusal must be journaled against the step that refused. A stop recorded
// under its predecessor's identity sends the next resume to the wrong state and
// hides which phase actually failed.
func TestStopNamesTheStepThatStopped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	journal, err := OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	position := newWalk()
	outcome := &Outcome{}
	step := route.Step{Agent: "agent-pr-reviewer", Objective: "review"}
	if _, err := stop(outcome, journal, planningRecord{RunID: "run-1"}, time.Now,
		"pull-request-reviewed", step, position, "pull-request-reviewed-1", "/tmp/instance",
		errors.New("no completed assistant turn")); err == nil {
		t.Fatal("stop did not report the cause")
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := OpenJournalRead(path)
	if err != nil {
		t.Fatal(err)
	}
	list := entries.Entries()
	if len(list) != 1 {
		t.Fatalf("entries = %d", len(list))
	}
	entry := list[0]
	if entry.StepID != "pull-request-reviewed-1" || entry.State != "pull-request-reviewed" ||
		entry.Agent != "agent-pr-reviewer" || entry.InstanceRunDir != "/tmp/instance" {
		t.Fatalf("stop entry names the wrong phase: %+v", entry)
	}
}

// The leaf is live for the duration of its step: the link exists while the agent
// answers and is gone when the step ends.
func TestRunMarksTheLeafLiveWhileItsStepRuns(t *testing.T) {
	replies := []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		`{"version":1,"step":"implemented-1","evidence":[]}`,
	}
	fixture := newFixture(t, replies)
	runDir := filepath.Dir(fixture.planning)
	leaf := writeLeafRecord(t, runDir, fixture.registryRoot, "project", 1)
	fixture.server.Close()
	var calls atomic.Int64
	var sawLive atomic.Bool
	fixture.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		index := int(calls.Add(1)) - 1
		if index >= len(replies) {
			index = len(replies) - 1
		}
		if index == 0 {
			link := filepath.Join(fixture.registryRoot, "_live", filepath.Base(leaf))
			if target, err := os.Readlink(link); err == nil && filepath.Clean(filepath.Join(filepath.Dir(link), target)) == filepath.Clean(leaf) {
				sawLive.Store(true)
			}
		}
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"id": "msg_1", "type": "assistant", "text": replies[index], "finish": "stop",
				"time": map[string]any{"completed": 1.0},
			}},
			"cursor": map[string]any{"next": nil},
		})
	}))
	t.Cleanup(fixture.server.Close)
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err == nil || outcome.Stopped != "implemented-1" {
		t.Fatalf("outcome = %+v err = %v", outcome, err)
	}
	if !sawLive.Load() {
		t.Fatal("the leaf was not live while its step ran")
	}
	if _, liveErr := os.Lstat(filepath.Join(fixture.registryRoot, "_live", filepath.Base(leaf))); !os.IsNotExist(liveErr) {
		t.Fatalf("the live link survived the stop: %v", liveErr)
	}
}

// A non-delivery terminal is recorded only when the route's authorised decision
// is present. The route closes at its declared terminal with the outcome.
func TestRunRecordsAnAuthorisedNonDeliveryTerminal(t *testing.T) {
	fixture := newFixture(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("selected-2", "work.selected", "artifact-selected-2.json"),
		evidenceReply("disposition-1", "work.disposition", "artifact-disposition.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	})
	for name, body := range map[string]string{
		"artifact-selected.json":    `{"outcome":"selected"}`,
		"artifact-implemented.json": `{"outcome":"retry"}`,
		"artifact-selected-2.json":  `{"outcome":"rejected"}`,
		"artifact-disposition.json": `{"outcome":"close"}`,
		"artifact-closed.json":      `{"outcome":"withdrawn","delivered":false,"authorizedBy":"human:operator","reason":"scope withdrawn","decidedAt":"2026-12-18T20:00:00Z"}`,
	} {
		if err := os.WriteFile(filepath.Join(fixture.target, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	freezeWorkflowStateDir(t, fixture)
	decisionPath := filepath.Join(t.TempDir(), "decision.json")
	decision := `{"v":1,"decision":"disposition","outcome":"withdrawn","authorizedBy":"human:operator","reason":"scope withdrawn","decidedAt":"2026-12-18T20:00:00Z"}`
	if err := os.WriteFile(decisionPath, []byte(decision), 0o600); err != nil {
		t.Fatal(err)
	}
	options := fixture.options(fixture.planning)
	options.DecisionPath = decisionPath
	outcome, err := Run(context.Background(), options)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.Terminal != "closed" {
		t.Fatalf("terminal = %q, want closed", outcome.Terminal)
	}
	workflow, err := readWorkflowRecord(planningFromFixture(t, fixture))
	if err != nil || workflow == nil || workflow.Status != StatusTerminal ||
		workflow.Terminal == nil || workflow.Terminal.Outcome != OutcomeWithdrawn ||
		workflow.Terminal.AuthorizedBy != "human:operator" || workflow.Terminal.Reason != "scope withdrawn" {
		t.Fatalf("workflow = %+v %v", workflow, err)
	}
}

// A holding state's authorised abandon is the route decision: it closes in the
// same run, without a separate --decision-file, and the archivist copies it.
func TestAHoldingDecisionClosesInTheSameRun(t *testing.T) {
	const holdingMachine = `{
  "version": 2, "id": "holding-close", "start": "selected",
  "states": {
    "selected": {"agents": ["router"], "next": [
      {"to": "implemented", "when": [{"evidence": "work.selected", "field": "outcome", "equals": "selected"}]},
      {"to": "disposition", "when": [{"evidence": "work.selected", "field": "outcome", "equals": "rejected"}]}
    ], "exit": ["work.selected"]},
    "implemented": {"agents": ["implementer"], "next": [
      {"to": "closed", "when": [{"evidence": "change.checkpointed", "field": "outcome", "equals": "complete"}]},
      {"to": "selected", "when": [{"evidence": "change.checkpointed", "field": "outcome", "equals": "retry"}]}
    ], "exit": ["change.checkpointed"]},
    "disposition": {"agents": ["router"], "next": [
      {"to": "selected", "when": [{"evidence": "findings.disposed", "field": "outcome", "equals": "revise"}]},
      {"to": "implemented", "when": [{"evidence": "findings.disposed", "field": "outcome", "equals": "resume"}]},
      {"to": "closed", "when": [{"evidence": "findings.disposed", "field": "outcome", "equals": "abandon"}]}
    ], "exit": ["findings.disposed"]},
    "closed": {"agents": ["router"], "next": [], "exit": ["route.closed"]}
  },
  "terminalStates": ["closed"], "holdingStates": ["disposition"], "maxVisits": 4, "onExhausted": "disposition"
}`
	fixture := newFixtureWithMachine(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected-rejected.json"),
		evidenceReply("disposition-1", "findings.disposed", "artifact-disposition.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}, "", holdingMachine)
	freezeWorkflowStateDir(t, fixture)
	for name, body := range map[string]string{
		"artifact-selected-rejected.json": `{"outcome":"rejected"}`,
		"artifact-disposition.json":       `{"outcome":"abandon","findings":[],"terminalOutcome":"withdrawn","authorizedBy":"human:operator","reason":"scope withdrawn","decidedAt":"2026-12-21T10:00:00Z"}`,
		"artifact-closed.json":            `{"outcome":"withdrawn","delivered":false,"authorizedBy":"human:operator","reason":"scope withdrawn","decidedAt":"2026-12-21T10:00:00Z","steps":[]}`,
	} {
		if err := os.WriteFile(filepath.Join(fixture.target, name), []byte(body+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.Terminal != "closed" {
		t.Fatalf("terminal = %q, want closed", outcome.Terminal)
	}
	workflow, err := readWorkflowRecord(planningFromFixture(t, fixture))
	if err != nil || workflow == nil || workflow.Status != StatusTerminal ||
		workflow.Terminal == nil || workflow.Terminal.Outcome != OutcomeWithdrawn ||
		workflow.Terminal.AuthorizedBy != "human:operator" {
		t.Fatalf("workflow = %+v err = %v, want the in-run authorised close", workflow, err)
	}
}
