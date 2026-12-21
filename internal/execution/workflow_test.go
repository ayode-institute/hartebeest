// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func workflowPlanning(t *testing.T) planningRecord {
	t.Helper()
	return planningRecord{
		RunID: "run-1", IssueRef: "owner/project#1",
		StateDir: t.TempDir(),
	}
}

func TestWorkflowRecordRoundTripsRunningSuspendedAndTerminal(t *testing.T) {
	for name, record := range map[string]WorkflowRecord{
		"running": {
			State: "implemented", StateKind: "work", Status: StatusRunning,
		},
		"suspended work": {
			State: "implemented", StateKind: "work", Status: StatusSuspended,
			Suspension: &Suspension{
				Reason: ReasonQuestion, Since: "2026-12-21T10:00:00Z",
				Question: "Which option?", Finding: "the record does not decide",
			},
		},
		"suspended holding": {
			State: "disposition", StateKind: "holding", Status: StatusSuspended,
			Suspension: &Suspension{
				Reason: ReasonDecision, Since: "2026-12-21T10:00:00Z",
				Finding: "missing infrastructure",
			},
		},
		"suspended lease": {
			State: "implemented", StateKind: "work", Status: StatusSuspended,
			Suspension: &Suspension{
				Reason: ReasonLease, Since: "2026-12-21T10:00:00Z",
				Lease: &LeaseSuspension{Pending: []string{"build:global"}, HeldBy: "hartebeest:#9", RetryCount: 2},
			},
		},
		"terminal delivered": {
			State: "closed", StateKind: "terminal", Status: StatusTerminal,
			Terminal: &TerminalCompletion{Outcome: OutcomeDelivered, Delivered: true},
		},
		"terminal authorised non-delivery": {
			State: "closed", StateKind: "terminal", Status: StatusTerminal,
			Terminal: &TerminalCompletion{
				Outcome: OutcomeWithdrawn, Delivered: false,
				AuthorizedBy: "human:operator", Reason: "scope withdrawn", DecidedAt: "2026-12-21T10:00:00Z",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			planning := workflowPlanning(t)
			if err := writeWorkflowRecord(planning, "step-1", "inst-1", record, nil); err != nil {
				t.Fatal(err)
			}
			got, err := readWorkflowRecord(planning)
			if err != nil {
				t.Fatal(err)
			}
			if got == nil || got.State != record.State || got.StateKind != record.StateKind ||
				got.Status != record.Status || got.Step != "step-1" || got.Instance != "inst-1" {
				t.Fatalf("record = %+v, want %+v", got, record)
			}
		})
	}
}

func TestWorkflowRecordRefusesVersionOne(t *testing.T) {
	planning := workflowPlanning(t)
	path := workflowRecordPath(planning)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"v":1,"state":"completed","run":"run-1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readWorkflowRecord(planning); err == nil || !strings.Contains(err.Error(), "version 1 is not 2") {
		t.Fatalf("version 1 = %v, want a refusal", err)
	}
}

func TestDecisionValidation(t *testing.T) {
	for name, decision := range map[string]DecisionRecord{
		"answer": {
			V: 1, Decision: "answer", Question: "Which option?", Answer: "Option A",
		},
		"revise": {
			V: 1, Decision: "revise", Answer: "Narrow the scope.",
		},
		"repair": {
			V: 1, Decision: "repair", Reason: "the runner is down",
		},
		"disposition": {
			V: 1, Decision: "disposition", Outcome: OutcomeWithdrawn,
			AuthorizedBy: "human:operator", Reason: "scope withdrawn", DecidedAt: "2026-12-21T10:00:00Z",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := ValidateDecision(&decision); err != nil {
				t.Fatalf("valid decision refused: %v", err)
			}
		})
	}
	for name, decision := range map[string]DecisionRecord{
		"answer without answer": {V: 1, Decision: "answer", Question: "Q"},
		"disposition delivered": {
			V: 1, Decision: "disposition", Outcome: OutcomeDelivered,
			AuthorizedBy: "human:operator", Reason: "x", DecidedAt: "2026-12-21T10:00:00Z",
		},
		"disposition without actor": {
			V: 1, Decision: "disposition", Outcome: OutcomeWithdrawn,
			Reason: "x", DecidedAt: "2026-12-21T10:00:00Z",
		},
		"unknown": {V: 1, Decision: "approve"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := ValidateDecision(&decision); err == nil {
				t.Fatal("invalid decision accepted")
			}
		})
	}
}

func TestTerminalCompletionRequiresDeliveryOrAuthority(t *testing.T) {
	delivered := TerminalCompletion{Outcome: OutcomeDelivered, Delivered: true}
	if err := ValidateTerminalCompletion(delivered, nil); err != nil {
		t.Fatalf("delivered completion refused: %v", err)
	}
	unauthorised := TerminalCompletion{Outcome: OutcomeWithdrawn}
	if err := ValidateTerminalCompletion(unauthorised, nil); err == nil {
		t.Fatal("non-delivery without authority accepted")
	}
	decision := &DecisionRecord{
		V: 1, Decision: "disposition", Outcome: OutcomeWithdrawn,
		AuthorizedBy: "human:operator", Reason: "scope withdrawn", DecidedAt: "2026-12-21T10:00:00Z",
	}
	authorised := TerminalCompletion{
		Outcome: OutcomeWithdrawn, Delivered: false,
		AuthorizedBy: "human:operator", Reason: "scope withdrawn", DecidedAt: "2026-12-21T10:00:00Z",
	}
	if err := ValidateTerminalCompletion(authorised, decision); err != nil {
		t.Fatalf("authorised completion refused: %v", err)
	}
	mismatch := authorised
	mismatch.Outcome = OutcomeSuperseded
	if err := ValidateTerminalCompletion(mismatch, decision); err == nil {
		t.Fatal("a completion whose outcome disagrees with the decision was accepted")
	}
	if err := ValidateTerminalCompletion(TerminalCompletion{Outcome: OutcomeDelivered}, nil); err == nil {
		t.Fatal("delivered=false with outcome delivered was accepted")
	}
}

func TestDependencyWakeWhen(t *testing.T) {
	if _, wake, err := ValidateDependency("owner/project#1", ""); err != nil || wake != WakeWhenTerminal {
		t.Fatalf("default wake = %q err=%v", wake, err)
	}
	if _, _, err := ValidateDependency("owner/project#1", "completed"); err == nil {
		t.Fatal("the retired completed wake token was accepted")
	}
	if _, wake, err := ValidateDependency("owner/project#1", OutcomeWithdrawn); err != nil || wake != OutcomeWithdrawn {
		t.Fatalf("outcome wake = %q err=%v", wake, err)
	}
}

func TestDependencyTerminalMismatchIsADecision(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"v":2,"ts":"2026-12-21T10:00:00Z","run":"dep","state":"closed","stateKind":"terminal","status":"terminal","terminal":{"outcome":"withdrawn","delivered":false,"authorizedBy":"human:operator","reason":"scope","decidedAt":"2026-12-21T10:00:00Z"}}`
	if err := os.WriteFile(filepath.Join(stateDir, "workflow.json"), []byte(body+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	decision, err := evaluateDependency(planningRecord{}, dir, OutcomeDelivered, nil)
	if err != nil {
		t.Fatal(err)
	}
	if decision.state != StatusSuspended || decision.attrs.Reason != ReasonDecision {
		t.Fatalf("decision = %+v, want a decision suspension, not a dependency wait", decision)
	}
}

func TestDecisionRecordRefusesUnknownFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "decision.json")
	body := `{"v":1,"decision":"answer","question":"Q","answer":"A","extra":true}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readDecisionRecord(path); err == nil {
		t.Fatal("a decision record with an unknown field was accepted")
	}
}
