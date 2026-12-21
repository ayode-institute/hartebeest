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
