// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package router

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeArtifact(t *testing.T, dir, name, body string) Evidence {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return Evidence{Name: strings.TrimSuffix(name, ".json"), Path: path}
}

// A disposition that names every finding, with a decision and a reason, passes.
func TestFindingsDisposedComplete(t *testing.T) {
	dir := t.TempDir()
	verdict := writeArtifact(t, dir, "feature-review.verdict.json",
		`{"verdict":"blocked","findings":[{"id":"F-1"},{"id":"F-2"}]}`)
	verdict.Name = "feature-review.verdict"
	disposed := writeArtifact(t, dir, "findings.disposed.json",
		`{"outcome":"accepted","findings":[{"id":"F-1","disposition":"accepted","reason":"addressed by the patch"},{"id":"F-2","disposition":"deferred","reason":"owner decision pending"}]}`)
	disposed.Name = "findings.disposed"
	if err := probeFindingsDisposed(context.Background(), Env{History: []Evidence{verdict, disposed}}); err != nil {
		t.Fatalf("a complete disposition was refused: %v", err)
	}
}

// A finding the decision does not name is the gap this check exists for.
func TestFindingsDisposedNamesWhatIsMissing(t *testing.T) {
	dir := t.TempDir()
	verdict := writeArtifact(t, dir, "feature-review.verdict.json",
		`{"verdict":"blocked","findings":[{"id":"F-1"},{"id":"F-2"}]}`)
	verdict.Name = "feature-review.verdict"
	disposed := writeArtifact(t, dir, "findings.disposed.json",
		`{"outcome":"accepted","findings":[{"id":"F-1","disposition":"accepted","reason":"ok"}]}`)
	disposed.Name = "findings.disposed"
	err := probeFindingsDisposed(context.Background(), Env{History: []Evidence{verdict, disposed}})
	if err == nil || !strings.Contains(err.Error(), "F-2") {
		t.Fatalf("an incomplete disposition passed: %v", err)
	}

	// A decision with no reason is not a decision.
	disposed = writeArtifact(t, dir, "findings.disposed.json",
		`{"outcome":"accepted","findings":[{"id":"F-1","disposition":"accepted","reason":"ok"},{"id":"F-2","disposition":"accepted"}]}`)
	disposed.Name = "findings.disposed"
	err = probeFindingsDisposed(context.Background(), Env{History: []Evidence{verdict, disposed}})
	if err == nil || !strings.Contains(err.Error(), "no disposition or reason") {
		t.Fatalf("a decision without a reason passed: %v", err)
	}
}

// A review that recorded no findings asks nothing of the disposition.
func TestFindingsDisposedWithoutFindings(t *testing.T) {
	dir := t.TempDir()
	verdict := writeArtifact(t, dir, "pull-request-review.verdict.json", `{"verdict":"approve","findings":[]}`)
	verdict.Name = "pull-request-review.verdict"
	disposed := writeArtifact(t, dir, "findings.disposed.json", `{"outcome":"accepted"}`)
	disposed.Name = "findings.disposed"
	if err := probeFindingsDisposed(context.Background(), Env{History: []Evidence{verdict, disposed}}); err != nil {
		t.Fatalf("an empty review was refused: %v", err)
	}
}

// A plan review hands the dispatcher findings too: a plan-stage disposition that
// decides without naming them is the same silence.
func TestFindingsDisposedCoversAPlanReview(t *testing.T) {
	dir := t.TempDir()
	verdict := writeArtifact(t, dir, "plan-review.verdict.json",
		`{"verdict":"request_changes","routing":"decide","findings":[{"id":"PV-10"}]}`)
	verdict.Name = "plan-review.verdict"
	disposed := writeArtifact(t, dir, "findings.disposed.json", `{"outcome":"abandon"}`)
	disposed.Name = "findings.disposed"
	err := probeFindingsDisposed(context.Background(), Env{History: []Evidence{verdict, disposed}})
	if err == nil || !strings.Contains(err.Error(), "PV-10") {
		t.Fatalf("a plan-stage decision that named nothing passed: %v", err)
	}
}
