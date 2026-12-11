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

func writeEvidence(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "artifact")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The journal's `decision` is what a reader answers a chronology question with.
// Each artifact class states its own decision, and an unknown artifact says
// nothing rather than something.
func TestDecisionSummaryStatesWhatTheStepDecided(t *testing.T) {
	verdict := writeEvidence(t, `{"verdict":"blocked","findings":[{"id":"ROUTE-CHRONOLOGY-4117"}]}`)
	if got := decisionSummary([]EvidenceRecord{{Name: "feature-review.verdict", Artifact: verdict}}); got != "verdict=blocked findings=[ROUTE-CHRONOLOGY-4117]" {
		t.Fatalf("verdict = %q", got)
	}

	disposed := writeEvidence(t, `{"outcome":"decided","findings":[{"id":"F-1","disposition":"Block"},{"id":"F-2","disposition":"Dismiss"}]}`)
	if got := decisionSummary([]EvidenceRecord{{Name: "findings.disposed", Artifact: disposed}}); got != "outcome=decided F-1=Block,F-2=Dismiss" {
		t.Fatalf("disposition = %q", got)
	}

	// The implementation packet writes the checkpoint in block form; the summary
	// must read it without a YAML dependency.
	checkpoint := writeEvidence(t, "stage: implemented\ncheckpoint: a9ebeb075337997b4\nworktreeStatus: clean\ndelivery: code\n")
	if got := decisionSummary([]EvidenceRecord{{Name: "change.checkpointed", Artifact: checkpoint}}); got != "checkpoint=a9ebeb075337997b4 delivery=code" {
		t.Fatalf("checkpoint = %q", got)
	}

	opened := writeEvidence(t, `{"opened":false,"reason":"P2 unavailable"}`)
	if got := decisionSummary([]EvidenceRecord{{Name: "pull-request.opened", Artifact: opened}}); got != "opened=false reason=P2 unavailable" {
		t.Fatalf("opened = %q", got)
	}

	unknown := writeEvidence(t, `{"anything":true}`)
	if got := decisionSummary([]EvidenceRecord{{Name: "other", Artifact: unknown}}); got != "" {
		t.Fatalf("an unknown artifact produced %q", got)
	}
	if got := decisionSummary(nil); got != "" {
		t.Fatalf("no evidence produced %q", got)
	}
}
