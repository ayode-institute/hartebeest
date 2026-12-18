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
	"time"
)

func workflowPlanning(t *testing.T) planningRecord {
	t.Helper()
	return planningRecord{
		RunID: "run-1", IssueRef: "owner/project#1",
		StateDir: t.TempDir(),
	}
}

func TestWorkflowRecordRoundTripsEveryCanonicalState(t *testing.T) {
	states := []string{
		WorkflowQueued, WorkflowActive, WorkflowWaitingForLease,
		WorkflowNeedsHuman, WorkflowFailed, WorkflowCompleted, WorkflowAbandoned,
	}
	for _, state := range states {
		t.Run(state, func(t *testing.T) {
			planning := workflowPlanning(t)
			attrs := WorkflowAttrs{}
			if state == WorkflowAbandoned {
				attrs = WorkflowAttrs{
					AbandonedBy: "human:operator", AbandonReason: "scope withdrawn",
					DecidedAt: "2026-12-18T20:00:00Z",
				}
			}
			if err := writeWorkflowRecord(planning, "step-1", "inst-1", state, attrs, nil); err != nil {
				t.Fatal(err)
			}
			record, err := readWorkflowRecord(planning)
			if err != nil {
				t.Fatal(err)
			}
			if record == nil || record.State != state || record.Step != "step-1" || record.Instance != "inst-1" {
				t.Fatalf("record = %+v, want %s", record, state)
			}
		})
	}
}

func TestWorkflowLegacyMapping(t *testing.T) {
	for raw, want := range map[string]string{
		"pending":       WorkflowQueued,
		"starting":      WorkflowActive,
		"running":       WorkflowActive,
		"lease-pending": WorkflowWaitingForLease,
		"lease pending": WorkflowWaitingForLease,
		"failed":        WorkflowFailed,
		"done":          WorkflowCompleted,
		"cancelled":     WorkflowAbandoned,
	} {
		got, legacy, err := CanonicalWorkflowState(raw)
		if err != nil || got != want || (!legacy && raw != "failed") {
			t.Errorf("%q = %q legacy=%t err=%v, want %q", raw, got, legacy, err, want)
		}
	}
	for _, raw := range []string{"suspended", "blocked", "gate-failed", "working", "stalled", "dead", "unmeasured", "paused"} {
		if _, _, err := CanonicalWorkflowState(raw); err == nil {
			t.Errorf("%q was accepted as a workflow state", raw)
		}
	}
}

func TestAbandonedRequiresAnAuthorizedActor(t *testing.T) {
	planning := workflowPlanning(t)
	for name, attrs := range map[string]WorkflowAttrs{
		"no actor":    {AbandonReason: "x", DecidedAt: "2026-12-18T20:00:00Z"},
		"bad actor":   {AbandonedBy: "agent:me", AbandonReason: "x", DecidedAt: "2026-12-18T20:00:00Z"},
		"no reason":   {AbandonedBy: "human:operator", DecidedAt: "2026-12-18T20:00:00Z"},
		"bad decided": {AbandonedBy: "human:operator", AbandonReason: "x", DecidedAt: "yesterday"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := writeWorkflowRecord(planning, "step-1", "inst-1", WorkflowAbandoned, attrs, nil); err == nil {
				t.Fatal("an unauthorized abandoned record was written")
			}
			record, err := readWorkflowRecord(planning)
			if err != nil {
				t.Fatal(err)
			}
			if record != nil {
				t.Fatalf("a refused write left a record: %+v", record)
			}
		})
	}
	for _, actor := range []string{"human:operator", "policy:abandon-on-duplicate"} {
		planning := workflowPlanning(t)
		attrs := WorkflowAttrs{AbandonedBy: actor, AbandonReason: "scope withdrawn", DecidedAt: "2026-12-18T20:00:00Z"}
		if err := writeWorkflowRecord(planning, "step-1", "inst-1", WorkflowAbandoned, attrs, nil); err != nil {
			t.Fatalf("%s was refused: %v", actor, err)
		}
		if record, err := readWorkflowRecord(planning); err != nil || record == nil || record.State != WorkflowAbandoned {
			t.Fatalf("record = %+v err=%v", record, err)
		}
	}
}

func TestWorkflowTransitionTable(t *testing.T) {
	legal := [][2]string{
		{WorkflowQueued, WorkflowActive}, {WorkflowQueued, WorkflowFailed}, {WorkflowQueued, WorkflowAbandoned},
		{WorkflowActive, WorkflowWaitingForLease}, {WorkflowActive, WorkflowNeedsHuman},
		{WorkflowActive, WorkflowFailed}, {WorkflowActive, WorkflowCompleted}, {WorkflowActive, WorkflowAbandoned},
		{WorkflowWaitingForLease, WorkflowActive}, {WorkflowWaitingForLease, WorkflowFailed}, {WorkflowWaitingForLease, WorkflowNeedsHuman},
		{WorkflowFailed, WorkflowQueued}, {WorkflowFailed, WorkflowActive}, {WorkflowFailed, WorkflowNeedsHuman},
		{WorkflowNeedsHuman, WorkflowActive}, {WorkflowNeedsHuman, WorkflowAbandoned},
	}
	for _, pair := range legal {
		if !WorkflowTransitionAllowed(pair[0], pair[1]) {
			t.Errorf("%s -> %s was refused", pair[0], pair[1])
		}
	}
	illegal := [][2]string{
		{WorkflowQueued, WorkflowCompleted}, {WorkflowQueued, WorkflowNeedsHuman},
		{WorkflowActive, WorkflowQueued}, {WorkflowWaitingForLease, WorkflowCompleted},
		{WorkflowWaitingForLease, WorkflowAbandoned}, {WorkflowFailed, WorkflowCompleted},
		{WorkflowNeedsHuman, WorkflowFailed}, {WorkflowCompleted, WorkflowActive},
		{WorkflowAbandoned, WorkflowActive}, {WorkflowCompleted, WorkflowAbandoned},
	}
	for _, pair := range illegal {
		if WorkflowTransitionAllowed(pair[0], pair[1]) {
			t.Errorf("%s -> %s was allowed", pair[0], pair[1])
		}
	}
}

func TestWorkflowGateAndNeedsHumanAttributesRoundTrip(t *testing.T) {
	planning := workflowPlanning(t)
	attrs := WorkflowAttrs{
		Gate: "api-check BVT", GateResult: "failed",
		Question: "The gate failed; repair, revise the plan, or abandon?",
		Finding:  "api-check: 2 scenarios failed",
	}
	if err := writeWorkflowRecord(planning, "api-checked-1", "inst-1", WorkflowNeedsHuman, attrs, nil); err != nil {
		t.Fatal(err)
	}
	record, err := readWorkflowRecord(planning)
	if err != nil {
		t.Fatal(err)
	}
	if record == nil || record.Gate != attrs.Gate || record.GateResult != "failed" ||
		record.Question != attrs.Question || record.Finding != attrs.Finding {
		t.Fatalf("record = %+v", record)
	}
	if record.State == "gate-failed" {
		t.Fatal("a gate failure became a state")
	}
}

func TestDecodeWorkflowRecordRefusesUnauthorizedAbandoned(t *testing.T) {
	raw := []byte(`{"v":1,"ts":"2026-12-18T20:00:00Z","run":"r","state":"abandoned","abandonReason":"x","decidedAt":"2026-12-18T20:00:00Z"}`)
	if _, err := DecodeWorkflowRecord(raw); err == nil || !strings.Contains(err.Error(), "abandonedBy") {
		t.Fatalf("err = %v, want the missing actor named", err)
	}
}

func TestWorkflowRecordTimeIsStable(t *testing.T) {
	planning := workflowPlanning(t)
	when := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	if err := writeWorkflowRecord(planning, "step-1", "inst-1", WorkflowActive, WorkflowAttrs{}, func() time.Time { return when }); err != nil {
		t.Fatal(err)
	}
	record, err := readWorkflowRecord(planning)
	if err != nil || record.TS != when.Format(time.RFC3339Nano) {
		t.Fatalf("record = %+v err=%v", record, err)
	}
}

func TestWorkflowForStopKeepsGateFailuresAsAttributes(t *testing.T) {
	for name, tc := range map[string]struct {
		reason  string
		failure string
		state   string
	}{
		"lease deadline":   {"lease pending deadline expired after 30m: build:global", failureInfrastructure, WorkflowFailed},
		"launch failure":   {"klipspringer launch refused: exit status 1", failureInfrastructure, WorkflowFailed},
		"routing decision": {"routing refused: no edge out of feature-reviewed", failureWork, WorkflowNeedsHuman},
		"gate failure":     {"api-check failed: two scenarios failed", failureWork, WorkflowNeedsHuman},
	} {
		t.Run(name, func(t *testing.T) {
			state, attrs := workflowForStop(tc.reason, tc.failure)
			if state != tc.state {
				t.Fatalf("state = %q, want %q", state, tc.state)
			}
			if tc.state == WorkflowFailed && attrs.LastError == "" {
				t.Fatal("a failed workflow must carry lastError")
			}
			if tc.state == WorkflowNeedsHuman && attrs.Question == "" {
				t.Fatal("a needs-human workflow must carry the question")
			}
			if name == "gate failure" && (attrs.Gate == "" || attrs.GateResult != "failed") {
				t.Fatalf("gate attributes = %+v", attrs)
			}
		})
	}
}

func TestGateFromEvidenceReadsOnlyAGateArtifact(t *testing.T) {
	dir := t.TempDir()
	gate := filepath.Join(dir, "gate.json")
	if err := os.WriteFile(gate, []byte(`{"passed":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	passed := filepath.Join(dir, "passed.json")
	if err := os.WriteFile(passed, []byte(`{"b":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other.json")
	if err := os.WriteFile(other, []byte(`{"passed":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if name, result, _ := gateFromEvidence([]EvidenceRecord{{Name: "api-check.passed", Artifact: gate}}); name != "api-check.passed" || result != "failed" {
		t.Fatalf("failed gate = %q %q", name, result)
	}
	if _, result, _ := gateFromEvidence([]EvidenceRecord{{Name: "infrastructure-check.green.passed", Artifact: passed}}); result != "passed" {
		t.Fatalf("passed gate = %q", result)
	}
	if name, result, _ := gateFromEvidence([]EvidenceRecord{{Name: "change.checkpointed", Artifact: other}}); name != "" || result != "" {
		t.Fatalf("a non-gate artifact produced %q %q", name, result)
	}
}
