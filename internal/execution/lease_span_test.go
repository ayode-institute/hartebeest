// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// A resume at a state inside a span must reacquire the span's lease. The
// in-memory schedule is gone; the journal's completed and routed rows are what
// reconstruct it.
func TestResumeInsideASpanAcquiresTheLease(t *testing.T) {
	client := &recordingLease{}
	fixture := newFixtureWithSpans(t, []string{
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("delivered-1", "delivery.recorded", "artifact-delivered.json"),
	}, []map[string]any{{
		"fromNode": "selected", "throughNode": "implemented", "leases": []string{"build:global"},
	}})
	options := fixture.options(fixture.planning)
	options.LeaseClient = client

	runDir := filepath.Dir(fixture.planning)
	planning, err := loadPlanning(runDir)
	if err != nil {
		t.Fatal(err)
	}
	selectedArtifact := filepath.Join(fixture.target, "artifact-selected.json")
	body, err := os.ReadFile(selectedArtifact)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	journal, err := OpenJournal(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Append(Entry{
		RunID: planning.RunID, StepID: "selected-1", State: "selected", Agent: "router",
		Outcome: "completed",
		Evidence: []EvidenceRecord{{
			Name: "work.selected", Artifact: selectedArtifact,
			SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(body)),
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := journal.Append(Entry{
		RunID: planning.RunID, State: "selected",
		FromState: "selected", ToState: "implemented", Outcome: "routed",
	}); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}

	outcome, err := Run(context.Background(), options)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if outcome.Stopped != "" {
		t.Fatalf("run stopped at %s", outcome.Stopped)
	}
	acquires, releases := client.recorded()
	if len(acquires) != 1 {
		t.Fatalf("acquisitions = %d, want the resumed step's lease", len(acquires))
	}
	if got := acquires[0].Resources; len(got) != 1 || got[0] != "build:global" {
		t.Fatalf("acquired resources = %v, want the open span's key", got)
	}
	if len(releases) != 1 || releases[0].LeaseID != "lse_7" {
		t.Fatalf("releases = %+v, want the resumed lease released", releases)
	}
}

// Leaving the span releases the lease before the next unleased step, even when
// that step needs no replacement keys.
func TestSpanExitReleasesTheLeaseBeforeAnUnleasedStep(t *testing.T) {
	client := &recordingLease{}
	fixture := newFixtureWithSpans(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("delivered-1", "delivery.recorded", "artifact-delivered.json"),
	}, []map[string]any{{
		"fromNode": "selected", "throughNode": "implemented", "leases": []string{"build:global"},
	}})
	options := fixture.options(fixture.planning)
	options.LeaseClient = client
	outcome, err := Run(context.Background(), options)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if outcome.Stopped != "" {
		t.Fatalf("run stopped at %s", outcome.Stopped)
	}
	acquires, releases := client.recorded()
	if len(acquires) != 1 || len(releases) != 1 {
		t.Fatalf("acquires/releases = %d/%d, want one of each", len(acquires), len(releases))
	}
	if got := readyLeaseID(t, outcome.RunDir, "delivered-1"); got != "" {
		t.Fatalf("the unleased step was launched with lease %q", got)
	}
}
