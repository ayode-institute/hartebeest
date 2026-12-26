// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"os"
	"path/filepath"
	"strings"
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

// The envelope names the evidence; the artifact makes the claim. #8426's merge
// answered with an artifact that said `stage: draft`, `status:
// refused_pending_lease_release` and `mergeCommit: null` — a refusal — and the
// step was recorded complete because only the envelope was checked for a draft
// marker. A draft artifact can never satisfy an exit gate.
func TestADraftArtifactCannotSatisfyAnExitGate(t *testing.T) {
	directory := t.TempDir()
	artifact := filepath.Join(directory, "development.merged")
	draft := `{"stage":"draft","class":"instruction","status":"refused_pending_lease_release","mergeCommit":null}`
	if err := os.WriteFile(artifact, []byte(draft), 0o600); err != nil {
		t.Fatal(err)
	}
	envelope := `{"version":1,"step":"merged-2","evidence":[{"name":"development.merged","artifact":"` + artifact + `"}]}`
	_, _, err := parseEvidence([]byte(envelope), "merged-2", []string{"development.merged"}, directory)
	if err == nil {
		t.Fatal("a draft artifact satisfied the exit gate")
	}
	if !strings.Contains(err.Error(), "stage=draft") {
		t.Fatalf("the refusal does not name the draft marker: %v", err)
	}

	// The same artifact, finished, is accepted: the marker is the only block.
	if err := os.WriteFile(artifact, []byte(`{"stage":"final","class":"instruction","status":"merged","mergeCommit":"abc123"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := parseEvidence([]byte(envelope), "merged-2", []string{"development.merged"}, directory); err != nil {
		t.Fatalf("a finished artifact was refused: %v", err)
	}
}

// Reaching a terminal is not delivery. #8426 reached `archived` with its
// publication blocked (`published: false`, no trunk write) and the leaf was
// indexed as succeeded, so the board certified an undelivered change. The
// terminal's own evidence now decides the index.
func TestTheTerminalEvidenceDecidesTheRegistryIndex(t *testing.T) {
	directory := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	delivered, declared := terminalCompletionFromEvidence([]EvidenceRecord{{Artifact: write("a.json", `{"outcome":"delivered","delivered":true}`)}})
	if !declared || !delivered.Delivered || delivered.Outcome != OutcomeDelivered {
		t.Fatalf("a delivered terminal read as declared=%v terminal=%+v", declared, delivered)
	}
	blocked, declared := terminalCompletionFromEvidence([]EvidenceRecord{{Artifact: write("b.json", `{"outcome":"withdrawn","delivered":false,"authorizedBy":"human:operator","reason":"superseded","decidedAt":"2026-12-21T10:00:00Z"}`)}})
	if !declared || blocked.Delivered || blocked.Outcome != OutcomeWithdrawn {
		t.Fatalf("a non-delivered terminal read as declared=%v terminal=%+v", declared, blocked)
	}
	// A terminal that declares no outcome is not a completion.
	if _, declared := terminalCompletionFromEvidence([]EvidenceRecord{{Artifact: write("c.json", `{"class":"instruction"}`)}}); declared {
		t.Fatal("an undeclared terminal was reported as a completion")
	}
	if _, declared := terminalCompletionFromEvidence(nil); declared {
		t.Fatal("no evidence was reported as a completion")
	}
}

// #8426: the delivery answered `"opened": "true"` — a string — and the exit gate
// accepted it because only the name was checked. The route then stopped at
// routing, after the BVT and both infrastructure checks had passed.
func TestAMalformedEvidenceFieldIsRefusedInTheStep(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "pull-request.opened")
	contract := map[string]map[string]string{"pull-request.opened": {"opened": "boolean"}}
	if err := os.WriteFile(path, []byte(`{"opened":"true"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	records := []EvidenceRecord{{Name: "pull-request.opened", Artifact: path}}
	err := validateEvidenceShape("pull-request-1", contract, records)
	if err == nil {
		t.Fatal("a string satisfied a boolean field")
	}
	if !strings.Contains(err.Error(), "must be a JSON boolean") {
		t.Fatalf("the refusal does not name the type: %v", err)
	}
	if err := os.WriteFile(path, []byte(`{"opened":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateEvidenceShape("pull-request-1", contract, records); err != nil {
		t.Fatalf("a well-typed field was refused: %v", err)
	}
	// An absent field is a defect, not a wildcard.
	if err := os.WriteFile(path, []byte(`{"other":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateEvidenceShape("pull-request-1", contract, records); err == nil {
		t.Fatal("an absent required field was accepted")
	}
}

// A machine may declare an integer field (#8751: deployment.phase.conflictCount).
// The shape check decodes JSON with UseNumber, so an integer is recognised rather
// than always reported as found float64.
func TestAnIntegerEvidenceFieldIsValidatedAsAnInteger(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "deployment.phase.json")
	contract := map[string]map[string]string{"deployment.phase": {"outcome": "string", "conflictCount": "integer"}}
	records := []EvidenceRecord{{Name: "deployment.phase", Artifact: path}}
	validate := func(body string) error {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return validateEvidenceShape("deploying-1", contract, records)
	}
	for _, body := range []string{
		`{"outcome":"next-build","conflictCount":0}`,
		`{"outcome":"next-build","conflictCount":2}`,
	} {
		if err := validate(body); err != nil {
			t.Fatalf("%s was refused: %v", body, err)
		}
	}
	for _, body := range []string{
		`{"outcome":"next-build","conflictCount":0.5}`,
		`{"outcome":"next-build","conflictCount":"0"}`,
		`{"outcome":"next-build","conflictCount":true}`,
	} {
		if err := validate(body); err == nil {
			t.Fatalf("%s was accepted as an integer", body)
		}
	}
}
