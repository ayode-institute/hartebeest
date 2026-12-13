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
	if got := decisionSummary([]EvidenceRecord{{Name: "feature-review.verdict", Artifact: verdict}}, nil); got != "verdict=blocked findings=[ROUTE-CHRONOLOGY-4117]" {
		t.Fatalf("verdict = %q", got)
	}

	disposed := writeEvidence(t, `{"outcome":"decided","findings":[{"id":"F-1","disposition":"Block"},{"id":"F-2","disposition":"Dismiss"}]}`)
	if got := decisionSummary([]EvidenceRecord{{Name: "findings.disposed", Artifact: disposed}}, nil); got != "outcome=decided F-1=Block,F-2=Dismiss" {
		t.Fatalf("disposition = %q", got)
	}

	// The implementation packet writes the checkpoint in block form; the summary
	// must read it without a YAML dependency.
	checkpoint := writeEvidence(t, "stage: implemented\ncheckpoint: a9ebeb075337997b4\nworktreeStatus: clean\ndelivery: code\n")
	if got := decisionSummary([]EvidenceRecord{{Name: "change.checkpointed", Artifact: checkpoint}}, nil); got != "checkpoint=a9ebeb075337997b4 delivery=code" {
		t.Fatalf("checkpoint = %q", got)
	}

	opened := writeEvidence(t, `{"opened":false,"reason":"P2 unavailable"}`)
	if got := decisionSummary([]EvidenceRecord{{Name: "pull-request.opened", Artifact: opened}}, nil); got != "opened=false reason=P2 unavailable" {
		t.Fatalf("opened = %q", got)
	}

	unknown := writeEvidence(t, `{"anything":true}`)
	if got := decisionSummary([]EvidenceRecord{{Name: "other", Artifact: unknown}}, nil); got != "" {
		t.Fatalf("an unknown artifact produced %q", got)
	}
	if got := decisionSummary(nil, nil); got != "" {
		t.Fatalf("no evidence produced %q", got)
	}
}

// An implementation row says which findings the visit's evidence names. The
// machine has no disposition -> fixing edge, so this is the only "fixer" a
// route can produce: the earlier review raised the id and this visit names it
// (#8341).
func TestDecisionSummaryNamesTheFindingsAnImplementationAddressed(t *testing.T) {
	prior := []Entry{{
		StepID: "feature-reviewed-3", State: "feature-reviewed", Outcome: "completed",
		Decision: "verdict=blocked findings=[VER-1-4117,COORD-VER-1-4117]",
	}}
	// The match is a whole id: naming COORD-VER-1-4117 does not also claim the
	// VER-1-4117 it contains.
	coordination := writeEvidence(t, "stage: implemented\nResult: COORD-VER-1-4117 was not this visit.\n")
	if got := decisionSummary([]EvidenceRecord{{Name: "change.checkpointed", Artifact: coordination}}, prior); got != "addressed=[COORD-VER-1-4117]" {
		t.Fatalf("checkpoint = %q, want only the whole id it names", got)
	}

	verification := writeEvidence(t, "stage: implemented\nResult: VER-1-4117 control-probe evidence supplied.\n")
	if got := decisionSummary([]EvidenceRecord{{Name: "change.checkpointed", Artifact: verification}}, prior); got != "addressed=[VER-1-4117]" {
		t.Fatalf("checkpoint = %q", got)
	}

	// A journal written before the decision existed still yields the ids: the
	// verdict artifact the row points at is the fallback.
	verdict := writeEvidence(t, `{"verdict":"blocked","findings":[{"id":"F2"}]}`)
	legacy := []Entry{{
		StepID: "reviewed-1", State: "reviewed", Outcome: "completed",
		Evidence: []EvidenceRecord{{Name: "feature-review.verdict", Artifact: verdict}},
	}}
	legacyCheckpoint := writeEvidence(t, "stage: implemented\nResult: F2 control evidence supplied.\n")
	if got := decisionSummary([]EvidenceRecord{{Name: "change.checkpointed", Artifact: legacyCheckpoint}}, legacy); got != "addressed=[F2]" {
		t.Fatalf("checkpoint = %q, want the id an older row's verdict artifact carries", got)
	}

	// An implementation that states its own addressed set does not need a prior
	// review row to read it.
	declared := writeEvidence(t, "stage: implemented\ndelivery: code\naddressed: VER-1-4117, F-2\n")
	if got := decisionSummary([]EvidenceRecord{{Name: "change.checkpointed", Artifact: declared}}, nil); got != "delivery=code addressed=[VER-1-4117,F-2]" {
		t.Fatalf("checkpoint = %q", got)
	}
}
