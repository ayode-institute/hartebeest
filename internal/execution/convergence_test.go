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

func fingerprintDocument(members ...string) *machine.Machine {
	return &machine.Machine{States: map[string]machine.State{
		"feature-reviewed": {
			Exit: []string{"feature-review.verdict"},
			Convergence: &machine.Convergence{
				Evidence: "feature-review.verdict", Findings: "findings", Fingerprint: members, After: 2, Route: "disposition",
			},
		},
		"disposition": {},
	}}
}

func findingFile(t *testing.T, findings string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "feature-review.verdict")
	body := `{"verdict":"request_changes","findings":[` + findings + `]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestConvergenceMatchesAStableFingerprintAcrossChangedIDs(t *testing.T) {
	document := fingerprintDocument("class", "scope")
	prior := Entry{Outcome: "completed", State: "feature-reviewed", Evidence: []EvidenceRecord{
		{Name: "feature-review.verdict", Artifact: findingFile(t, `{"id":"ROUND-ONE","class":"contract","scope":"owner"},{"id":"OTHER","class":"contract","scope":"elsewhere"}`)},
	}}
	current := []EvidenceRecord{{Name: "feature-review.verdict", Artifact: findingFile(t, `{"id":"ROUND-TWO","class":"contract","scope":"owner"}`)}}
	target, repeated := convergenceRoute(document, "feature-reviewed", current, []Entry{prior})
	if target != "disposition" || len(repeated) != 1 || repeated[0] != `["contract","owner"]` {
		t.Fatalf("target = %q repeated = %v", target, repeated)
	}
	changed := []EvidenceRecord{{Name: "feature-review.verdict", Artifact: findingFile(t, `{"id":"ROUND-TWO","class":"contract","scope":"different"}`)}}
	if target, repeated := convergenceRoute(document, "feature-reviewed", changed, []Entry{prior}); target != "" || len(repeated) != 0 {
		t.Fatalf("a changed fingerprint converged to %q with %v", target, repeated)
	}
}

func TestConvergenceFingerprintSkipsMissingNullAndEmptyMembers(t *testing.T) {
	document := fingerprintDocument("class", "scope")
	prior := Entry{Outcome: "completed", State: "feature-reviewed", Evidence: []EvidenceRecord{
		{Name: "feature-review.verdict", Artifact: findingFile(t, `{"id":"A","class":"contract","scope":"owner"}`)},
	}}
	for name, finding := range map[string]string{
		"missing member": `{"id":"B","class":"contract"}`,
		"null member":    `{"id":"B","class":"contract","scope":null}`,
		"empty member":   `{"id":"B","class":"contract","scope":""}`,
	} {
		t.Run(name, func(t *testing.T) {
			current := []EvidenceRecord{{Name: "feature-review.verdict", Artifact: findingFile(t, finding)}}
			if target, repeated := convergenceRoute(document, "feature-reviewed", current, []Entry{prior}); target != "" || len(repeated) != 0 {
				t.Fatalf("finding with %s converged to %q with %v", name, target, repeated)
			}
		})
	}
}

func TestConvergenceFingerprintCanonicalizesJSONValues(t *testing.T) {
	document := fingerprintDocument("topic")
	prior := Entry{Outcome: "completed", State: "feature-reviewed", Evidence: []EvidenceRecord{
		{Name: "feature-review.verdict", Artifact: findingFile(t, `{"id":"A","topic":{"b":2,"a":1}}`)},
	}}
	current := []EvidenceRecord{{Name: "feature-review.verdict", Artifact: findingFile(t, `{"id":"B","topic":{ "a" : 1, "b" : 2 }}`)}}
	target, repeated := convergenceRoute(document, "feature-reviewed", current, []Entry{prior})
	if target != "disposition" || len(repeated) != 1 || repeated[0] != `[{"a":1,"b":2}]` {
		t.Fatalf("target = %q repeated = %v", target, repeated)
	}
}

func TestConvergenceFingerprintPreservesLargeJSONNumbers(t *testing.T) {
	document := fingerprintDocument("topic")
	prior := Entry{Outcome: "completed", State: "feature-reviewed", Evidence: []EvidenceRecord{
		{Name: "feature-review.verdict", Artifact: findingFile(t, `{"id":"A","topic":9007199254740993}`)},
	}}
	current := []EvidenceRecord{{Name: "feature-review.verdict", Artifact: findingFile(t, `{"id":"B","topic":9007199254740992}`)}}
	if target, repeated := convergenceRoute(document, "feature-reviewed", current, []Entry{prior}); target != "" || len(repeated) != 0 {
		t.Fatalf("distinct large integers shared a fingerprint: %q %v", target, repeated)
	}
}
