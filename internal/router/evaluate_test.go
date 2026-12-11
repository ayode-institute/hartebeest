// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package router

import (
	"testing"
)

// Evaluate is the resolver's whole contract: every edge out of a state, whether
// its guards hold, and the reason either way. A caller that needs to show an
// ambiguity must not have to re-implement the guard rule to do it.
func TestEvaluateReportsEveryEdgeAndWhy(t *testing.T) {
	m := loadMachine(t, reviewMachine)
	verdict := artifact(t, `{"verdict":"approve"}`)
	results, err := Evaluate(Input{Machine: m, From: "plan-reviewed", History: []Evidence{{Name: "plan-review.verdict", Path: verdict}}})
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("edges = %d, want 2", len(results))
	}
	if !results[0].Satisfied || results[0].To != "implemented" {
		t.Fatalf("approve edge = %+v", results[0])
	}
	if results[1].Satisfied || results[1].To != "planned" {
		t.Fatalf("request_changes edge = %+v", results[1])
	}
	if results[1].Reason == "" {
		t.Fatal("an unmet edge carries no reason")
	}
}

// An evidence set that satisfies two edges must be reportable as ambiguous, not
// silently ordered: this is the shape that stopped #8334 at feature-reviewed.
func TestEvaluateDeclaresAnAmbiguity(t *testing.T) {
	m := loadMachine(t, `{
  "version": 1, "id": "ambiguous", "start": "s",
  "states": {
    "s": {"agents": ["a"], "next": [
      {"to": "x", "when": [{"evidence": "e", "field": "v", "equals": "approve"}]},
      {"to": "y", "when": [{"evidence": "f", "field": "delivery", "equals": "none"}]}
    ], "exit": ["e", "f"]},
    "x": {"agents": ["a"], "next": [], "exit": ["done"]},
    "y": {"agents": ["a"], "next": [], "exit": ["done"]}
  },
  "terminal": ["x", "y"], "maxVisits": 2
}`)
	e := artifact(t, `{"v":"approve"}`)
	f := artifact(t, `{"delivery":"none"}`)
	results, err := Evaluate(Input{Machine: m, From: "s", History: []Evidence{{Name: "e", Path: e}, {Name: "f", Path: f}}})
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	satisfied := 0
	for _, result := range results {
		if result.Satisfied {
			satisfied++
		}
	}
	if satisfied != 2 {
		t.Fatalf("satisfied = %d, want 2: %+v", satisfied, results)
	}
	if _, err := Select(Input{Machine: m, From: "s", History: []Evidence{{Name: "e", Path: e}, {Name: "f", Path: f}}}); err == nil {
		t.Fatal("Select accepted an ambiguous machine")
	}
}
