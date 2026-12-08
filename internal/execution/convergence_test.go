// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

func convergenceDocument() *machine.Machine {
	return &machine.Machine{States: map[string]machine.State{
		"feature-reviewed": {
			Exit: []string{"feature-review.verdict"},
			Convergence: &machine.Convergence{
				Evidence: "feature-review.verdict", Findings: "findings", ID: "id", After: 2, Route: "disposition",
			},
		},
		"disposition": {},
	}}
}

func verdictFile(t *testing.T, ids ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "feature-review.verdict")
	body := `{"verdict":"request_changes","findings":[`
	for index, id := range ids {
		if index > 0 {
			body += ","
		}
		body += `{"id":"` + id + `","class":"contract"}`
	}
	body += `]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A finding that survives one fixing visit and appears in the second review is
// a convergence failure; the state's declared route wins over the verdict edge.
func TestConvergenceRoutesARepeatedFinding(t *testing.T) {
	prior := Entry{Outcome: "completed", State: "feature-reviewed", Evidence: []EvidenceRecord{
		{Name: "feature-review.verdict", Artifact: verdictFile(t, "F2", "F4")},
	}}
	current := []EvidenceRecord{{Name: "feature-review.verdict", Artifact: verdictFile(t, "F2", "F5")}}
	target, repeated := convergenceRoute(convergenceDocument(), "feature-reviewed", current, []Entry{prior})
	if target != "disposition" || len(repeated) != 1 || repeated[0] != "F2" {
		t.Fatalf("target = %q repeated = %v", target, repeated)
	}
}

// The first review has nothing to compare, and a review whose finding set has
// moved on is progress rather than a loop.
func TestConvergenceNeedsThePriorReviewAndARepeatedID(t *testing.T) {
	document := convergenceDocument()
	current := []EvidenceRecord{{Name: "feature-review.verdict", Artifact: verdictFile(t, "F2")}}
	if target, _ := convergenceRoute(document, "feature-reviewed", current, nil); target != "" {
		t.Fatalf("the first review converged to %q", target)
	}
	prior := Entry{Outcome: "completed", State: "feature-reviewed", Evidence: []EvidenceRecord{
		{Name: "feature-review.verdict", Artifact: verdictFile(t, "F3")},
	}}
	if target, _ := convergenceRoute(document, "feature-reviewed", current, []Entry{prior}); target != "" {
		t.Fatalf("a changed finding set converged to %q", target)
	}
}
