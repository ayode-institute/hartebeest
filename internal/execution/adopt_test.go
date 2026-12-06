// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func sidecarSteer(t *testing.T, runDir, text string) []byte {
	t.Helper()
	entry := Entry{
		RunID: "run-adopt", StepID: "planned-8", State: "planned", Outcome: "steer",
		Steer: &SteerRecord{SessionID: "ses_1", InboxID: "msg_1", Text: text, TextDigest: "digest"},
		At:    time.Now().UTC().Format(time.RFC3339Nano),
	}
	encoded, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, steerSidecarPath), append(encoded, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	return encoded
}

// A steer delivered to a live step cannot be written by the process that sent it: the
// run holds the journal. It is written beside the journal and the run adopts it, so the
// journal stays the single record of what the agent was told.
func TestASteerWrittenBesideTheJournalIsAdopted(t *testing.T) {
	runDir := t.TempDir()
	journalPath := filepath.Join(runDir, "journal.jsonl")
	journal, err := OpenJournal(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	sidecarSteer(t, runDir, "OWNER DECISION — resolve F-new-1")

	result, err := adoptSteers(journal, journalPath, runDir)
	if err != nil {
		t.Fatalf("adopt: %v", err)
	}
	if result.Adopted != 1 {
		t.Fatalf("adopted %d, want 1", result.Adopted)
	}
	read, err := OpenJournalRead(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, entry := range read.Entries() {
		if entry.Steer != nil && entry.Steer.AdoptedFrom != "" {
			found++
			if entry.Steer.AdoptedDigest == "" {
				t.Fatal("the adopted row carries no digest, so it cannot be proved against the file")
			}
			if entry.Steer.Text != "OWNER DECISION — resolve F-new-1" {
				t.Fatalf("the adopted row lost the instruction: %q", entry.Steer.Text)
			}
			if entry.Outcome != "steer" {
				t.Fatalf("adopted as %q", entry.Outcome)
			}
		}
	}
	if found != 1 {
		t.Fatalf("adopted rows in the journal = %d, want 1", found)
	}
	if _, err := os.Stat(filepath.Join(runDir, steerSidecarPath)); !os.IsNotExist(err) {
		t.Fatal("the sidecar survived its adoption")
	}
}

// Adoption is idempotent by digest: a crash between appending and removing the file
// re-adopts nothing, because the row is already there with the same digest.
func TestAdoptionIsIdempotentByDigest(t *testing.T) {
	runDir := t.TempDir()
	journalPath := filepath.Join(runDir, "journal.jsonl")
	journal, err := OpenJournal(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	line := sidecarSteer(t, runDir, "one instruction")
	if _, err := adoptSteers(journal, journalPath, runDir); err != nil {
		t.Fatal(err)
	}
	// The file comes back with the same content, as it would after a crash.
	if err := os.WriteFile(filepath.Join(runDir, steerSidecarPath), line, 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := adoptSteers(journal, journalPath, runDir)
	if err != nil {
		t.Fatal(err)
	}
	if second.Adopted != 0 {
		t.Fatalf("re-adopted %d rows", second.Adopted)
	}
	read, _ := OpenJournalRead(journalPath)
	steers := 0
	for _, entry := range read.Entries() {
		if entry.Steer != nil {
			steers++
		}
	}
	if steers != 1 {
		t.Fatalf("steer rows = %d, want 1", steers)
	}
}

// A line that cannot be read is kept, not dropped: losing an intervention is worse than
// reporting it again on the next pass.
func TestAnUnreadableSidecarLineIsKept(t *testing.T) {
	runDir := t.TempDir()
	journalPath := filepath.Join(runDir, "journal.jsonl")
	journal, err := OpenJournal(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	if err := os.WriteFile(filepath.Join(runDir, steerSidecarPath), []byte("not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := adoptSteers(journal, journalPath, runDir)
	if err != nil {
		t.Fatal(err)
	}
	if result.Adopted != 0 {
		t.Fatalf("adopted %d unreadable rows", result.Adopted)
	}
	body, err := os.ReadFile(filepath.Join(runDir, steerSidecarPath))
	if err != nil || string(body) != "not json\n" {
		t.Fatalf("the unreadable line was not kept: %q %v", body, err)
	}
}
