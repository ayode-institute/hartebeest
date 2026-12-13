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

// The two exact questions #4117 asked the route-query responder, from
// steps/feature-reviewed-3/query.response.json and
// steps/feature-reviewed-4/query.response.json.
const (
	questionFeatureReviewed3 = "In the run record for this route, did the immediately preceding feature review submit finding VER-1-4117 as request_changes, and did any intervening fixer record explicitly resolve it? Return the predecessor review/finding ID and disposition only."
	questionFeatureReviewed4 = "For this route's authoritative run chronology, was the immediately preceding feature review before feature-reviewed-4 the feature-reviewed-3 verdict, which submitted VER-1-4117 as blocked (not request_changes), and did implemented-2 intervene as the fixer recording VER-1-4117 resolved? Return the predecessor review ID, verdict/finding state, intervening fixer status if known; if unavailable say so."
)

// The journal is the run's chronology. A responder that reads it must be able
// to answer both #4117 questions without opening an artifact: the predecessor
// review's verdict and findings, the disposition's outcomes, and the
// implementation visit whose evidence names the finding (#8341).
func TestTheJournalAnswersThe4117ChronologyQuestions(t *testing.T) {
	directory := t.TempDir()
	journalPath := filepath.Join(directory, "journal.jsonl")
	journal, err := OpenJournal(journalPath)
	if err != nil {
		t.Fatal(err)
	}

	// Feature-reviewed-3 is blocked with VER-1-4117 and the coordination
	// finding; disposition-2 accepts and dispositions both; implemented-2 is
	// the visit whose checkpoint names VER-1-4117; feature-reviewed-4 no longer
	// carries VER-1-4117.
	reviews := map[string]EvidenceRecord{
		"feature-reviewed-3": writeJournalEvidence(t, "feature-review.verdict",
			`{"verdict":"blocked","findings":[{"id":"VER-1-4117"},{"id":"COORD-VER-1-4117"}]}`),
		"implemented-2": writeJournalEvidence(t, "change.checkpointed",
			"# Issue #4117 — residue-gate implementation checkpoint\n\nstage: final\nStep: implemented-2\nResult: approved residue-gate end state proved; VER-1-4117 control-probe evidence supplied for all three changed verification artifacts.\n"),
		"feature-reviewed-4": writeJournalEvidence(t, "feature-review.verdict",
			`{"verdict":"blocked","findings":[{"id":"COORD-VER-1-4117"}]}`),
	}
	disposed := writeJournalEvidence(t, "findings.disposed",
		`{"outcome":"accepted","findings":[{"id":"VER-1-4117","disposition":"Block"},{"id":"COORD-VER-1-4117","disposition":"Dismiss"}]}`)

	for _, step := range []struct {
		id, state string
		record    EvidenceRecord
	}{
		{"feature-reviewed-3", "feature-reviewed", reviews["feature-reviewed-3"]},
		{"disposition-2", "disposition", disposed},
		{"implemented-2", "implemented", reviews["implemented-2"]},
		{"feature-reviewed-4", "feature-reviewed", reviews["feature-reviewed-4"]},
	} {
		records := []EvidenceRecord{step.record}
		if err := journal.Append(Entry{
			RunID: "20261210T235434Z-6b1f997a7b454158", StepID: step.id, State: step.state,
			Outcome: "completed", Evidence: records,
			Decision: decisionSummary(records, journal.Entries()),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}

	record, err := OpenJournalRead(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	entries := record.Entries()
	byStep := make(map[string]Entry, len(entries))
	for _, entry := range entries {
		if entry.Outcome == "completed" {
			byStep[entry.StepID] = entry
		}
	}

	for step, want := range map[string]string{
		"feature-reviewed-3": "verdict=blocked findings=[VER-1-4117,COORD-VER-1-4117]",
		"disposition-2":      "outcome=accepted VER-1-4117=Block,COORD-VER-1-4117=Dismiss",
		"implemented-2":      "addressed=[VER-1-4117]",
		"feature-reviewed-4": "verdict=blocked findings=[COORD-VER-1-4117]",
	} {
		if got := byStep[step].Decision; got != want {
			t.Fatalf("%s decision = %q, want %q", step, got, want)
		}
	}

	t.Run("feature-reviewed-3 has no prior review and answers none", func(t *testing.T) {
		t.Logf("question: %s", questionFeatureReviewed3)
		if got := answerChronology(entries, "feature-reviewed-3", "VER-1-4117"); got != "none" {
			t.Fatalf("answer = %q, want none; a run with no prior review must not escalate", got)
		}
	})

	t.Run("feature-reviewed-4 names the blocked predecessor and the visit that addressed it", func(t *testing.T) {
		t.Logf("question: %s", questionFeatureReviewed4)
		got := answerChronology(entries, "feature-reviewed-4", "VER-1-4117")
		for _, want := range []string{
			"feature-reviewed-3 verdict=blocked findings=[VER-1-4117,COORD-VER-1-4117]",
			"implemented-2 addressed=[VER-1-4117]",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("answer = %q, want it to contain %q", got, want)
			}
		}
		// The resolved finding is absent from this review's findings, and the
		// implementation's evidence names it: the fixer check #8341 defines.
		if containsID(decisionFindingIDs(byStep["feature-reviewed-4"].Decision), "VER-1-4117") {
			t.Fatalf("feature-reviewed-4 still raises VER-1-4117: %q", byStep["feature-reviewed-4"].Decision)
		}
	})

	t.Run("a repeated finding is on both review rows", func(t *testing.T) {
		third := decisionFindingIDs(byStep["feature-reviewed-3"].Decision)
		fourth := decisionFindingIDs(byStep["feature-reviewed-4"].Decision)
		if !containsID(third, "COORD-VER-1-4117") || !containsID(fourth, "COORD-VER-1-4117") {
			t.Fatalf("third = %v, fourth = %v, want COORD-VER-1-4117 on both", third, fourth)
		}
	})
}

func writeJournalEvidence(t *testing.T, name, body string) EvidenceRecord {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return EvidenceRecord{Name: name, Artifact: path}
}

// answerChronology reads the journal the way the route-query responder must:
// the preceding completed review, then the implementation visit after it whose
// evidence names the finding. No predecessor is an answer, not an escalation.
func answerChronology(entries []Entry, stepID, finding string) string {
	review, ok := precedingReview(entries, stepID)
	if !ok {
		return "none"
	}
	answer := review.StepID + " " + review.Decision
	if fixer, ok := addressingVisit(entries, review.StepID, finding); ok {
		answer += "; " + fixer.StepID + " " + fixer.Decision
	}
	return answer
}

func precedingReview(entries []Entry, stepID string) (Entry, bool) {
	for index, entry := range entries {
		if entry.StepID != stepID || entry.Outcome != "completed" {
			continue
		}
		for back := index - 1; back >= 0; back-- {
			prior := entries[back]
			if prior.Outcome == "completed" && prior.State == "feature-reviewed" {
				return prior, true
			}
		}
		return Entry{}, false
	}
	return Entry{}, false
}

// addressingVisit is the implementation between a review and the next review
// whose evidence names the finding. A finding absent from the next review and
// named here is what "the fixer resolved it" means on this machine, which has
// no disposition -> fixing edge (#8341).
func addressingVisit(entries []Entry, reviewStep, finding string) (Entry, bool) {
	seen := false
	for _, entry := range entries {
		if entry.StepID == reviewStep && entry.Outcome == "completed" {
			seen = true
			continue
		}
		if !seen || entry.Outcome != "completed" {
			continue
		}
		if entry.State == "feature-reviewed" {
			return Entry{}, false
		}
		if entry.State == "implemented" && containsID(decisionAddressedIDs(entry.Decision), finding) {
			return entry, true
		}
	}
	return Entry{}, false
}
