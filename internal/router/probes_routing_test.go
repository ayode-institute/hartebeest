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

// A decide with nothing to decide sends a local correction to the dispatcher and
// spends the plan's last revision on an abandonment.
func TestPlanReviewDecisionRefusesADecideWithoutAnOwner(t *testing.T) {
	dir := t.TempDir()
	verdict := writeArtifact(t, dir, "plan-review.verdict.json",
		`{"routing":"decide","findings":[{"id":"PR3-F1","decision":"plan"},{"id":"PR3-F2","decision":"plan"}]}`)
	verdict.Name = "plan-review.verdict"
	err := probePlanReviewDecision(context.Background(), Env{History: []Evidence{verdict}})
	if err == nil || !strings.Contains(err.Error(), "PR3-F1") {
		t.Fatalf("a decide with no owner finding passed: %v", err)
	}
	verdict = writeArtifact(t, dir, "plan-review.verdict.json",
		`{"routing":"decide","findings":[{"id":"PR1-F1","decision":"owner"}]}`)
	verdict.Name = "plan-review.verdict"
	if err := probePlanReviewDecision(context.Background(), Env{History: []Evidence{verdict}}); err != nil {
		t.Fatalf("a real decision was refused: %v", err)
	}
}

// An editorial finding is a description-only correction the decision owner
// applies, so it justifies a decide routing just as an owner choice does. Without
// this, a route cannot route a wording fix to the owner at all, and the plan
// revision budget pays for prose.
func TestPlanReviewDecisionAcceptsAnEditorialFinding(t *testing.T) {
	dir := t.TempDir()
	verdict := writeArtifact(t, dir, "plan-review.verdict.json",
		`{"routing":"decide","findings":[{"id":"PR-2","decision":"editorial"},{"id":"PR-3","decision":"plan"}]}`)
	verdict.Name = "plan-review.verdict"
	if err := probePlanReviewDecision(context.Background(), Env{History: []Evidence{verdict}}); err != nil {
		t.Fatalf("a decide carrying an editorial finding was refused: %v", err)
	}
	// A decide with neither an owner nor an editorial finding is still refused.
	verdict = writeArtifact(t, dir, "plan-review.verdict.json",
		`{"routing":"decide","findings":[{"id":"PR-4","decision":"plan"}]}`)
	verdict.Name = "plan-review.verdict"
	if err := probePlanReviewDecision(context.Background(), Env{History: []Evidence{verdict}}); err == nil {
		t.Fatal("a decide with only plan findings was accepted")
	}
}
