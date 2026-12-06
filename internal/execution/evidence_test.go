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
)

// A reviewer whose step is about routing wrote the verdict's `routing` into its
// reply as well, and the envelope decoder refused the unknown field — a review
// with one finding left died at the envelope after fifty minutes. An extra field is
// noise; a missing required field is still a defect.
func TestTheReplyEnvelopeIgnoresAnExtraField(t *testing.T) {
	directory := t.TempDir()
	artifact := filepath.Join(directory, "plan-review.verdict.json")
	if err := os.WriteFile(artifact, []byte(`{"routing":"revise"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	envelope := `{"version":1,"step":"plan-reviewed-10","routing":"revise","evidence":[{"name":"plan-review.verdict","artifact":"` + artifact + `"}],"handoff":{"to":"planned","for":"agent-planning","summary":"the plan must change"}}`
	records, _, err := parseEvidence([]byte(envelope), "plan-reviewed-10", []string{"plan-review.verdict"}, directory)
	if err != nil {
		t.Fatalf("an extra field refused a complete reply: %v", err)
	}
	if len(records) != 1 || records[0].Name != "plan-review.verdict" {
		t.Fatalf("records = %+v", records)
	}
	// The fields that matter must still be enforced.
	if _, _, err := parseEvidence([]byte(`{"version":1,"step":"wrong","evidence":[{"name":"plan-review.verdict","artifact":"`+artifact+`"}]}`),
		"plan-reviewed-10", []string{"plan-review.verdict"}, directory); err == nil {
		t.Fatal("a reply naming another step was accepted")
	}
	if _, _, err := parseEvidence([]byte(`{"version":1,"step":"plan-reviewed-10","evidence":[]}`),
		"plan-reviewed-10", []string{"plan-review.verdict"}, directory); err == nil {
		t.Fatal("a reply missing its required evidence was accepted")
	}
}
