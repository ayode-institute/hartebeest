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

// A refusal must name what refused it: an empty block gives the disposition
// nothing to decide and the reviewer nothing to act on.
func TestVerdictFindingsRefuseAnEmptyBlock(t *testing.T) {
	dir := t.TempDir()
	empty := writeArtifact(t, dir, "feature-review.verdict.json", `{"verdict":"blocked","routing":null,"findings":[]}`)
	empty.Name = "feature-review.verdict"
	err := probeVerdictFindings(context.Background(), Env{History: []Evidence{empty}})
	if err == nil || !strings.Contains(err.Error(), "no finding") {
		t.Fatalf("an empty block passed: %v", err)
	}

	thin := writeArtifact(t, dir, "pull-request-review.verdict.json", `{"verdict":"blocked","findings":[{"id":"B-1"}]}`)
	thin.Name = "pull-request-review.verdict"
	if err := probeVerdictFindings(context.Background(), Env{History: []Evidence{thin}}); err == nil || !strings.Contains(err.Error(), "B-1") {
		t.Fatalf("a finding without a failure or criterion passed: %v", err)
	}

	complete := writeArtifact(t, dir, "feature-review.verdict.json",
		`{"verdict":"blocked","findings":[{"id":"F-1","failure":"x is wrong","resolutionCriterion":"make x right"}]}`)
	complete.Name = "feature-review.verdict"
	if err := probeVerdictFindings(context.Background(), Env{History: []Evidence{complete}}); err != nil {
		t.Fatalf("a complete block was refused: %v", err)
	}

	approve := writeArtifact(t, dir, "feature-review.verdict.json", `{"verdict":"approve","findings":[]}`)
	approve.Name = "feature-review.verdict"
	if err := probeVerdictFindings(context.Background(), Env{History: []Evidence{approve}}); err != nil {
		t.Fatalf("an approval was refused: %v", err)
	}
}

// A criterion is the one field a producer spells in its own words. The taxonomy
// calls it "resolution criterion"; a review records it as resolution_criterion as
// often as resolutionCriterion. Either is the field; requiring one spelling
// refuses a complete finding over a capital letter, which stopped #4117 twice.
func TestVerdictFindingsAcceptsEitherCriterionSpelling(t *testing.T) {
	dir := t.TempDir()
	snake := writeArtifact(t, dir, "feature-review.verdict.json",
		`{"verdict":"blocked","findings":[{"id":"VER-1","failure":"no control probe","resolution_criterion":"record the red run"}]}`)
	snake.Name = "feature-review.verdict"
	if err := probeVerdictFindings(context.Background(), Env{History: []Evidence{snake}}); err != nil {
		t.Fatalf("a snake_case criterion was refused: %v", err)
	}

	camel := writeArtifact(t, dir, "feature-review.verdict.json",
		`{"verdict":"blocked","findings":[{"id":"VER-1","failure":"no control probe","resolutionCriterion":"record the red run"}]}`)
	camel.Name = "feature-review.verdict"
	if err := probeVerdictFindings(context.Background(), Env{History: []Evidence{camel}}); err != nil {
		t.Fatalf("a camelCase criterion was refused: %v", err)
	}

	schema := writeArtifact(t, dir, "feature-review.verdict.json",
		`{"verdict":"blocked","findings":[{"id":"VER-1","failure":"no control probe","resolution":"record the red run"}]}`)
	schema.Name = "feature-review.verdict"
	if err := probeVerdictFindings(context.Background(), Env{History: []Evidence{schema}}); err != nil {
		t.Fatalf("the schema's resolution field was refused: %v", err)
	}

	missing := writeArtifact(t, dir, "feature-review.verdict.json",
		`{"verdict":"blocked","findings":[{"id":"VER-1","failure":"no control probe","requirement":"something"}]}`)
	missing.Name = "feature-review.verdict"
	err := probeVerdictFindings(context.Background(), Env{History: []Evidence{missing}})
	if err == nil {
		t.Fatal("a finding with no criterion passed")
	}
	if !strings.Contains(err.Error(), "resolutionCriterion") {
		t.Fatalf("the refusal does not name the key it wants: %v", err)
	}
}
