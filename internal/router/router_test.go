// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package router

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

const reviewMachine = `{
  "version": 1,
  "id": "review",
  "start": "planned",
  "states": {
    "planned": {"agents": ["planner"], "next": ["plan-reviewed"], "exit": ["plan.accepted"]},
    "plan-reviewed": {
      "agents": ["reviewer"],
      "next": [
        {"to": "implemented", "when": [{"evidence": "plan-review.verdict", "field": "verdict", "equals": "approve"}]},
        {"to": "planned", "when": [{"evidence": "plan-review.verdict", "field": "verdict", "equals": "request_changes"}]}
      ],
      "exit": ["plan-review.verdict"]
    },
    "implemented": {"agents": ["implementer"], "next": [], "exit": ["change.checkpointed"]}
  },
  "terminal": ["implemented"],
  "maxVisits": 3
}`

func loadMachine(t *testing.T, document string) *machine.Machine {
	t.Helper()
	m, err := machine.Parse([]byte(document))
	if err != nil {
		t.Fatalf("machine: %v", err)
	}
	return m
}

func artifact(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "artifact.json")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatalf("artifact: %v", err)
	}
	return path
}

// The incident this package exists to prevent: a reviewer asked for changes and
// the walk advanced into implementation. It must take the edge back to planning.
func TestSelectRoutesARejectionBackToPlanning(t *testing.T) {
	m := loadMachine(t, reviewMachine)
	history := []Evidence{{Name: "plan-review.verdict", Path: artifact(t, `{"verdict":"request_changes"}`)}}
	decision, err := Select(Input{Machine: m, From: "plan-reviewed", History: history})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if decision.To != "planned" {
		t.Fatalf("routed to %q; a request_changes verdict must return to planning", decision.To)
	}
	if !strings.Contains(decision.Reason(), "request_changes") {
		t.Fatalf("reason does not name the verdict: %q", decision.Reason())
	}
}

func TestSelectRoutesAnApprovalIntoImplementation(t *testing.T) {
	m := loadMachine(t, reviewMachine)
	history := []Evidence{{Name: "plan-review.verdict", Path: artifact(t, `{"verdict":"approve"}`)}}
	decision, err := Select(Input{Machine: m, From: "plan-reviewed", History: history})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if decision.To != "implemented" {
		t.Fatalf("routed to %q", decision.To)
	}
}

// A verdict the machine never anticipated stops the walk and says what it saw.
func TestSelectRefusesAnOutcomeNoEdgeAccepts(t *testing.T) {
	m := loadMachine(t, reviewMachine)
	history := []Evidence{{Name: "plan-review.verdict", Path: artifact(t, `{"verdict":"shrug"}`)}}
	_, err := Select(Input{Machine: m, From: "plan-reviewed", History: history})
	if !errors.Is(err, ErrRouting) {
		t.Fatalf("Select = %v; want ErrRouting", err)
	}
	for _, want := range []string{"no edge out of", "implemented", "planned", "shrug"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal should mention %q: %v", want, err)
		}
	}
}

// An edge cannot be satisfied by evidence the run never produced.
func TestSelectRefusesWithoutTheNamedEvidence(t *testing.T) {
	m := loadMachine(t, reviewMachine)
	_, err := Select(Input{Machine: m, From: "plan-reviewed"})
	if !errors.Is(err, ErrRouting) || !strings.Contains(err.Error(), "was not produced") {
		t.Fatalf("Select = %v; want a not-produced refusal", err)
	}
}

func TestSelectRefusesAnAmbiguousMachine(t *testing.T) {
	m := loadMachine(t, `{
      "version": 1, "id": "ambiguous", "start": "a",
      "states": {
        "a": {"agents": ["x"], "next": [
          {"to": "b", "when": [{"evidence": "e", "field": "v", "in": ["yes", "no"]}]},
          {"to": "c", "when": [{"evidence": "e", "field": "v", "in": ["yes", "maybe"]}]}
        ], "exit": ["e"]},
        "b": {"agents": ["x"], "next": [], "exit": ["f"]},
        "c": {"agents": ["x"], "next": [], "exit": ["g"]}
      },
      "terminal": ["b", "c"], "maxVisits": 1
    }`)
	history := []Evidence{{Name: "e", Path: artifact(t, `{"v":"yes"}`)}}
	_, err := Select(Input{Machine: m, From: "a", History: history})
	if !errors.Is(err, ErrRouting) || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("Select = %v; want an ambiguity refusal", err)
	}
}

// A guard fired, but the target's precondition is shut: that is a stop, not a
// reroute around the closed door.
func TestEntryVetoesAnEdgeTheGuardsAllowed(t *testing.T) {
	edge := machine.Edge{To: "implemented", Requires: []machine.Requirement{
		{Condition: "agent-implementation:P2", Check: "checkout-present"},
	}}
	err := Entry(context.Background(), edge, Env{Cwd: filepath.Join(t.TempDir(), "absent")})
	if !errors.Is(err, ErrRouting) {
		t.Fatalf("Entry = %v; want ErrRouting", err)
	}
	if !strings.Contains(err.Error(), "agent-implementation:P2") {
		t.Fatalf("refusal should name the agent's own condition: %v", err)
	}
}

func TestEntryAcceptsAPresentCheckout(t *testing.T) {
	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, ".git"), 0700); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	edge := machine.Edge{To: "implemented", Requires: []machine.Requirement{
		{Condition: "agent-implementation:P2", Check: "checkout-present"},
	}}
	if err := Entry(context.Background(), edge, Env{Cwd: directory}); err != nil {
		t.Fatalf("Entry: %v", err)
	}
}

func TestEntryRefusesAnUnknownCheck(t *testing.T) {
	edge := machine.Edge{To: "x", Requires: []machine.Requirement{{Condition: "P1", Check: "vibes"}}}
	err := Entry(context.Background(), edge, Env{})
	if !errors.Is(err, ErrRouting) || !strings.Contains(err.Error(), "vibes") {
		t.Fatalf("Entry = %v; want an unknown-check refusal", err)
	}
}

// A probe a machine may name must be registered, not merely defined: an
// unregistered one refuses every transition that names it.
func TestPlanRevisionBudgetIsRegistered(t *testing.T) {
	if !KnownCheck("plan-revision-budget") {
		t.Fatal("plan-revision-budget is not a registered check")
	}
}

// The plan loop is bounded by the machine, not only by the reviewer's prose:
// the initial plan and planRevisionsAllowed revisions are allowed, and the run
// after them is refused however the edge was declared. The number is the
// constant, not a literal: the test pinned 2 and a real plan needed 3.
func TestPlanRevisionBudgetRefusesTheRunPastItsRevisions(t *testing.T) {
	plans := func(count int) []Evidence {
		history := make([]Evidence, count)
		for index := range history {
			history[index] = Evidence{Name: "plan.accepted"}
		}
		return history
	}
	for count := 0; count <= planRevisionsAllowed; count++ {
		if err := probePlanRevisionBudget(context.Background(), Env{History: plans(count)}); err != nil {
			t.Fatalf("%d accepted plans failed the probe: %v", count, err)
		}
	}
	if err := probePlanRevisionBudget(context.Background(), Env{History: plans(planRevisionsAllowed + 1)}); err == nil {
		t.Fatalf("planning run %d passed the revise budget", planRevisionsAllowed+1)
	}
}

// The governance probe: implementation may not begin on a plan the reviewer sent
// back, however the edge was declared.
func TestPlanApprovedProbeRefusesARejectedPlan(t *testing.T) {
	history := []Evidence{{Name: "plan-review.verdict", Path: artifact(t, `{"verdict":"request_changes"}`)}}
	if err := probePlanApproved(context.Background(), Env{History: history}); err == nil {
		t.Fatal("a request_changes verdict passed the plan-approved probe")
	}
	approved := []Evidence{{Name: "plan-review.verdict", Path: artifact(t, `{"verdict":"approve"}`)}}
	if err := probePlanApproved(context.Background(), Env{History: approved}); err != nil {
		t.Fatalf("an approved plan failed the probe: %v", err)
	}
}

// Explain reports a shut gate rather than deciding the edge: the agent that
// chooses the evidence is the one that needs to know.
func TestExplainReportsOpenShutAndUnverifiable(t *testing.T) {
	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, ".git"), 0700); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	edge := machine.Edge{To: "planned", Requires: []machine.Requirement{
		{Condition: "agent-planning:P2", Check: "checkout-present"},
		{Condition: "agent-plan-reviewer:two-revise-cycles", Check: "plan-revision-budget"},
		{Condition: "P3", Check: "vibes"},
	}}
	spent := make([]Evidence, planRevisionsAllowed+1)
	for index := range spent {
		spent[index] = Evidence{Name: "plan.accepted"}
	}
	statuses := Explain(context.Background(), edge, Env{Cwd: directory, History: spent})
	if len(statuses) != 3 {
		t.Fatalf("Explain returned %d statuses, want 3", len(statuses))
	}
	if !statuses[0].Satisfied {
		t.Fatalf("checkout-present reported shut: %+v", statuses[0])
	}
	if statuses[1].Satisfied || statuses[1].Unverifiable {
		t.Fatalf("a spent revise budget reported usable: %+v", statuses[1])
	}
	if !strings.Contains(statuses[1].Detail, "revise cycles") {
		t.Fatalf("the shut gate does not say why: %+v", statuses[1])
	}
	if !statuses[2].Unverifiable || statuses[2].Satisfied {
		t.Fatalf("an undecidable check reported usable: %+v", statuses[2])
	}
}
