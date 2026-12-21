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
)

// A refused question suspends the route at the state that asked it. The step
// does not advance to its blocked disposition edge: the answer returns here.
func TestAQuestionRefusalSuspendsAtTheCurrentStep(t *testing.T) {
	fixture := newFixture(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
	})
	freezeWorkflowStateDir(t, fixture)
	runDir := filepath.Dir(fixture.planning)
	stepDir := filepath.Join(runDir, "steps", "selected-1")
	if err := os.MkdirAll(stepDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stepDir, "question.json"), []byte(`{
      "version": 1, "step": "selected-1",
      "question": {"questions": [{"question": "Which approach should this route take?"}]}
    }`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stepDir, "query.response.json"), []byte(`{
      "version": 1, "step": "selected-1",
      "response": {"decision": "escalate", "reason": "the record does not settle the choice", "owner": "human:operator"}
    }`), 0o600); err != nil {
		t.Fatal(err)
	}
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err == nil || outcome.Stopped != "selected-1" {
		t.Fatalf("outcome = %+v err = %v, want a suspension at selected-1", outcome, err)
	}
	workflow, readErr := readWorkflowRecord(planningFromFixture(t, fixture))
	if readErr != nil || workflow == nil || workflow.Status != StatusSuspended ||
		workflow.State != "selected" || workflow.Suspension == nil ||
		workflow.Suspension.Reason != ReasonQuestion ||
		!strings.Contains(workflow.Suspension.Question, "Which approach") ||
		!strings.Contains(workflow.Suspension.Finding, "human:operator") {
		t.Fatalf("workflow = %+v err = %v, want a question suspension at selected", workflow, readErr)
	}
}

// An answered question is not a question suspension when the step later stops
// for another reason.
func TestAnAnsweredQuestionDoesNotBecomeTheStopReason(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "question.json"), []byte(`{"version":1,"at":"2026-12-21T10:00:00Z","question":{"questions":[{"question":"Which?"}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "query.response.json"), []byte(`{"version":1,"at":"2026-12-21T10:00:01Z","response":{"decision":"answer","reason":"A"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	suspension := suspensionForStop("routing refused: no edge", failureWork, dir)
	if suspension.Reason != ReasonDecision {
		t.Fatalf("reason = %q, want decision for an answered question", suspension.Reason)
	}
}

// The escalation record is the authoritative handoff: it carries the
// correlation ID and wins over the private question/response files. A hard
// infrastructure stop caused by the escalation is still a question suspension.
func TestEscalationRecordIsTheAuthoritativeHandoff(t *testing.T) {
	dir := t.TempDir()
	escalation := `{"version":1,"correlationId":"esc-1","step":"planned-1","at":"2026-12-21T10:00:00Z","question":"Which approach?","decision":"escalate","reason":"the record does not settle it","owner":"human:operator"}`
	if err := os.WriteFile(filepath.Join(dir, "escalation.json"), []byte(escalation), 0o600); err != nil {
		t.Fatal(err)
	}
	got, ok := readStepQuestion(dir)
	if !ok || got.CorrelationID != "esc-1" || got.Question != "Which approach?" ||
		!strings.Contains(got.Finding, "human:operator") || !strings.HasSuffix(got.DecisionRef, "escalation.json") {
		t.Fatalf("question = %+v ok=%t", got, ok)
	}
	suspension := suspensionForStop("infrastructure failure", failureInfrastructure, dir)
	if suspension.Reason != ReasonQuestion || suspension.Question != "Which approach?" ||
		suspension.DecisionRef != filepath.Join(dir, "escalation.json") {
		t.Fatalf("suspension = %+v, want the question escalation", suspension)
	}
}

// A decision answering an escalation must carry the escalation's correlation
// ID. A mismatch is refused before the route is replayed.
func TestDecisionCorrelationMustMatchTheEscalation(t *testing.T) {
	fixture := newFixture(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
	})
	planning := freezeWorkflowStateDir(t, fixture)
	escalation := filepath.Join(t.TempDir(), "escalation.json")
	if err := os.WriteFile(escalation, []byte(`{"version":1,"correlationId":"esc-1","step":"selected-1","at":"2026-12-21T10:00:00Z","question":"Which?","decision":"escalate","reason":"needs a decision"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeWorkflowRecord(planning, "selected-1", "inst-1", WorkflowRecord{
		State: "selected", StateKind: "work", Status: StatusSuspended,
		Suspension: &Suspension{Reason: ReasonQuestion, Since: "2026-12-21T10:00:00Z", Question: "Which?", DecisionRef: escalation},
	}, nil); err != nil {
		t.Fatal(err)
	}
	decisionPath := filepath.Join(t.TempDir(), "decision.json")
	if err := os.WriteFile(decisionPath, []byte(`{"v":1,"correlationId":"esc-wrong","decision":"answer","question":"Which?","answer":"A"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	options := fixture.options(fixture.planning)
	options.DecisionPath = decisionPath
	if _, err := Run(context.Background(), options); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("Run = %v, want a correlation mismatch", err)
	}
}

func TestStoredDecisionOnlyAppliesToItsSuspension(t *testing.T) {
	planning := planningRecord{RunID: "run-1", StateDir: t.TempDir()}
	escalation := filepath.Join(t.TempDir(), "escalation.json")
	if err := os.WriteFile(escalation, []byte(`{"version":1,"correlationId":"esc-1","question":"Which?","decision":"escalate","reason":"needs a decision"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeWorkflowRecord(planning, "selected-1", "inst-1", WorkflowRecord{
		State: "selected", StateKind: "work", Status: StatusSuspended,
		Suspension: &Suspension{Reason: ReasonQuestion, Since: "2026-12-21T10:00:00Z", DecisionRef: escalation},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if !storedDecisionApplies(planning, &DecisionRecord{V: 1, Decision: "answer", Question: "Which?", Answer: "A", CorrelationID: "esc-1"}) {
		t.Fatal("the matching stored decision was ignored")
	}
	if storedDecisionApplies(planning, &DecisionRecord{V: 1, Decision: "answer", Question: "Which?", Answer: "A", CorrelationID: "esc-2"}) {
		t.Fatal("a decision for another escalation was applied")
	}
	if err := writeWorkflowRecord(planning, "selected-1", "inst-1", WorkflowRecord{
		State: "selected", StateKind: "work", Status: StatusRunning,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if storedDecisionApplies(planning, &DecisionRecord{V: 1, Decision: "answer", Question: "Which?", Answer: "A", CorrelationID: "esc-1"}) {
		t.Fatal("a stored decision was applied to a running route")
	}
}
