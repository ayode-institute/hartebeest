// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package router

import (
	"context"
	"strings"
	"testing"
)

// A revise that carries an owner decision is the route the defect took: the
// planner is asked to choose, and the choice comes back as new findings.
func TestPlanReviewRoutingRefusesAReviseWithAnOwnerDecision(t *testing.T) {
	dir := t.TempDir()
	verdict := writeArtifact(t, dir, "plan-review.verdict.json",
		`{"routing":"revise","findings":[{"id":"F1","decision":"owner"},{"id":"F2","decision":"plan"}]}`)
	verdict.Name = "plan-review.verdict"
	err := probePlanReviewRouting(context.Background(), Env{History: []Evidence{verdict}})
	if err == nil || !strings.Contains(err.Error(), "F1") {
		t.Fatalf("a revise carrying an owner decision passed: %v", err)
	}

	// All-local findings are a revise, and a decide is a decide.
	verdict = writeArtifact(t, dir, "plan-review.verdict.json",
		`{"routing":"revise","findings":[{"id":"F2","decision":"plan"}]}`)
	verdict.Name = "plan-review.verdict"
	if err := probePlanReviewRouting(context.Background(), Env{History: []Evidence{verdict}}); err != nil {
		t.Fatalf("a local revise was refused: %v", err)
	}
	verdict = writeArtifact(t, dir, "plan-review.verdict.json",
		`{"routing":"decide","findings":[{"id":"F1","decision":"owner"}]}`)
	verdict.Name = "plan-review.verdict"
	if err := probePlanReviewRouting(context.Background(), Env{History: []Evidence{verdict}}); err != nil {
		t.Fatalf("a decide was refused: %v", err)
	}
}
