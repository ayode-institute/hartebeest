// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package router

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

const reviewMachine = `{
  "version": 2,
  "id": "review",
  "start": "planned",
  "states": {
    "planned": {"agents": ["planner"], "next": ["plan-reviewed"], "exit": ["plan.accepted"]},
    "plan-reviewed": {
      "agents": ["reviewer"],
      "next": [
        {"to": "implemented", "when": [{"evidence": "plan-review.verdict", "field": "routing", "equals": "approve"}]},
        {"to": "planned", "when": [{"evidence": "plan-review.verdict", "field": "routing", "equals": "revise"}]}
      ],
      "exit": ["plan-review.verdict"]
    },
    "implemented": {"agents": ["implementer"], "next": [], "exit": ["change.checkpointed"]}
  },
  "terminalStates": ["implemented"],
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
	history := []Evidence{{Name: "plan-review.verdict", Path: artifact(t, `{"routing":"revise"}`)}}
	decision, err := Select(Input{Machine: m, From: "plan-reviewed", History: history})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if decision.To != "planned" {
		t.Fatalf("routed to %q; a revise verdict must return to planning", decision.To)
	}
	if !strings.Contains(decision.Reason(), "revise") {
		t.Fatalf("reason does not name the verdict: %q", decision.Reason())
	}
}

func TestSelectRoutesAnApprovalIntoImplementation(t *testing.T) {
	m := loadMachine(t, reviewMachine)
	history := []Evidence{{Name: "plan-review.verdict", Path: artifact(t, `{"routing":"approve"}`)}}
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
	history := []Evidence{{Name: "plan-review.verdict", Path: artifact(t, `{"routing":"shrug"}`)}}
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

func TestGuardReadErrorNamesTheQualifiedAbsentField(t *testing.T) {
	edge := machine.Edge{To: "archived", When: []machine.Guard{{
		Evidence: "change.checkpointed", Field: "delivery", Equals: json.RawMessage(`"none"`),
	}}}
	history := []Evidence{{Name: "change.checkpointed", Path: artifact(t, `{}`)}}
	reason, _, satisfied := evaluate(edge, history)
	if satisfied {
		t.Fatal("an absent delivery field satisfied the guard")
	}
	if !strings.Contains(reason, "change.checkpointed.delivery") {
		t.Fatalf("reason does not name the qualified absent field: %q", reason)
	}
}

func TestSelectRefusesAnAmbiguousMachine(t *testing.T) {
	m := loadMachine(t, `{
      "version": 2, "id": "ambiguous", "start": "a",
      "states": {
        "a": {"agents": ["x"], "next": [
          {"to": "b", "when": [{"evidence": "e", "field": "v", "in": ["yes", "no"]}]},
          {"to": "c", "when": [{"evidence": "e", "field": "v", "in": ["yes", "maybe"]}]}
        ], "exit": ["e"]},
        "b": {"agents": ["x"], "next": [], "exit": ["f"]},
        "c": {"agents": ["x"], "next": [], "exit": ["g"]}
      },
      "terminalStates": ["b", "c"], "maxVisits": 1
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

// A budget requirement is resolved from the client's machine declaration, not
// from a probe name baked into the router.
func TestBudgetCheckIsDeclaredByMachine(t *testing.T) {
	document := &machine.Machine{
		States: map[string]machine.State{"custom-step": {Exit: []string{"custom.done"}}},
		Budgets: map[string]machine.Budget{
			"custom-budget": {TargetStep: "custom-step", Limit: 2},
		},
	}
	if !KnownCheckFor(document, "budget:custom-budget") {
		t.Fatal("declared budget check is not known")
	}
	if KnownCheckFor(document, "budget:missing-budget") {
		t.Fatal("undeclared budget check was reported known")
	}
	if KnownCheckFor(&machine.Machine{}, "budget:custom-budget") {
		t.Fatal("budget check was known without its declaration")
	}
	edge := machine.Edge{To: "custom-step", Requires: []machine.Requirement{
		{Condition: "P1", Check: "budget:custom-budget"},
	}}
	if err := Entry(context.Background(), edge, Env{Machine: document}); err != nil {
		t.Fatalf("declared budget refused an unspent machine: %v", err)
	}
}

// A step budget counts completed visits to its declared target step: evidence
// from another state does not spend it, and the run at the limit is refused.
func TestDeclaredBudgetCountsCompletedTargetStepVisits(t *testing.T) {
	document := &machine.Machine{
		States: map[string]machine.State{"custom-step": {Exit: []string{"custom.done"}}},
		Budgets: map[string]machine.Budget{
			"custom-budget": {TargetStep: "custom-step", Limit: 2, Description: "custom visits"},
		},
	}
	history := func(count int) []Evidence {
		items := make([]Evidence, count)
		for index := range items {
			items[index] = Evidence{Name: "custom.done"}
		}
		return items
	}
	for count := 0; count < 2; count++ {
		if err := probeBudget(context.Background(), Env{Machine: document, History: history(count)}, "custom-budget"); err != nil {
			t.Fatalf("%d completed visits failed the budget: %v", count, err)
		}
	}
	err := probeBudget(context.Background(), Env{Machine: document, History: history(2)}, "custom-budget")
	if err == nil {
		t.Fatal("a route at its declared budget was allowed another visit")
	}
	for _, want := range []string{`budget "custom-budget" exhausted`, "2 of 2", `"custom-step"`, "custom visits"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal does not say %q: %v", want, err)
		}
	}
	if err := probeBudget(context.Background(), Env{Machine: document, History: []Evidence{
		{Name: "other.evidence"}, {Name: "plan.accepted"},
	}}, "custom-budget"); err != nil {
		t.Fatalf("unrelated evidence spent the budget: %v", err)
	}
}

// The old probe names remain only for frozen machine documents until Phase 4
// removes the compatibility path.
func TestLegacyBudgetProbesRemainRegistered(t *testing.T) {
	for _, name := range []string{"plan-revision-budget", "route-cycle-budget"} {
		if !KnownCheck(name) {
			t.Fatalf("legacy probe %s is not registered", name)
		}
	}
}

// The governance probe: implementation may not begin on a plan the reviewer sent
// back, however the edge was declared. The approval signal is `verdict`; an
// artifact that predates the field falls back to `routing`.
func TestPlanApprovedProbeReadsTheApprovalSignal(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr bool
	}{
		{"verdict approve", `{"verdict":"approve"}`, false},
		{"verdict approve with routing decide", `{"verdict":"approve","routing":"decide"}`, false},
		{"verdict request_changes", `{"verdict":"request_changes"}`, true},
		{"verdict wins over an approving routing", `{"verdict":"request_changes","routing":"approve"}`, true},
		{"legacy routing approve", `{"routing":"approve"}`, false},
		{"legacy routing decide", `{"routing":"decide"}`, true},
		{"neither field", `{"findings":[]}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			history := []Evidence{{Name: "plan-review.verdict", Path: artifact(t, tc.body)}}
			err := probePlanApproved(context.Background(), Env{History: history})
			if tc.wantErr && err == nil {
				t.Fatal("the probe passed a plan it should refuse")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("the probe refused an approved plan: %v", err)
			}
		})
	}
	if err := probePlanApproved(context.Background(), Env{}); err == nil {
		t.Fatal("the probe passed with no plan-review.verdict")
	}
}

// Explain reports a shut gate rather than deciding the edge: the agent that
// chooses the evidence is the one that needs to know.
func TestExplainReportsOpenShutAndUnverifiable(t *testing.T) {
	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, ".git"), 0700); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	document := &machine.Machine{
		States: map[string]machine.State{
			"planning": {Exit: []string{"plan.accepted"}},
			"planned":  {Agents: []string{"agent-planning"}},
		},
		Budgets: map[string]machine.Budget{
			"planning-visits": {TargetStep: "planning", Limit: 4, Description: "planning visits"},
		},
	}
	edge := machine.Edge{To: "planned", Requires: []machine.Requirement{
		{Condition: "agent-planning:P2", Check: "checkout-present"},
		{Condition: "agent-planning:P5", Check: "budget:planning-visits"},
		{Condition: "P3", Check: "vibes"},
	}}
	spent := make([]Evidence, 4)
	for index := range spent {
		spent[index] = Evidence{Name: "plan.accepted"}
	}
	statuses := Explain(context.Background(), edge, Env{Cwd: directory, Machine: document, History: spent})
	if len(statuses) != 3 {
		t.Fatalf("Explain returned %d statuses, want 3", len(statuses))
	}
	if !statuses[0].Satisfied {
		t.Fatalf("checkout-present reported shut: %+v", statuses[0])
	}
	if statuses[1].Satisfied || statuses[1].Unverifiable {
		t.Fatalf("a spent declared budget reported usable: %+v", statuses[1])
	}
	if !strings.Contains(statuses[1].Detail, "budget \"planning-visits\" exhausted") {
		t.Fatalf("the shut gate does not say why: %+v", statuses[1])
	}
	if !statuses[2].Unverifiable || statuses[2].Satisfied {
		t.Fatalf("an undecidable check reported usable: %+v", statuses[2])
	}
}

// A review of a pull request that does not exist is not a review. One route spawned
// twelve of them on nine refused deliveries (#4117), each reporting "no pull request
// exists to review", and the delivery had already recorded why it could not open one.
func TestDeliveryOpenedRefusesAReviewOfNothing(t *testing.T) {
	dir := t.TempDir()
	refused := writeArtifact(t, dir, "pull-request.opened.json",
		`{"opened":false,"reason":"Precheck blocked: complete-BVT"}`)
	refused.Name = "pull-request.opened"
	err := probeDeliveryOpened(context.Background(), Env{History: []Evidence{refused}})
	if err == nil {
		t.Fatal("a refused delivery passed the review precondition")
	}
	for _, want := range []string{"did not open a pull request", "Precheck blocked", "disposition"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal does not say %q: %v", want, err)
		}
	}

	opened := writeArtifact(t, dir, "opened.json", `{"opened":true}`)
	opened.Name = "pull-request.opened"
	if err := probeDeliveryOpened(context.Background(), Env{History: []Evidence{opened}}); err != nil {
		t.Fatalf("an opened pull request was refused: %v", err)
	}
	// No delivery evidence yet is not a refusal: the precondition governs a review.
	if err := probeDeliveryOpened(context.Background(), Env{}); err != nil {
		t.Fatalf("an empty history was refused: %v", err)
	}
}
