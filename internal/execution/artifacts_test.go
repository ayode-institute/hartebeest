// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The instance directory holds the runner's own files and the Klipspringer
// subtree. Neither is an agent's product, so neither may read as a checkpoint.
func TestObserveArtifactsIgnoresHarnessOutput(t *testing.T) {
	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "prompt.txt"), "prompt")
	writeFile(t, filepath.Join(directory, "launch.json"), "{}")
	writeFile(t, filepath.Join(directory, "launch.log"), "log")
	writeFile(t, filepath.Join(directory, "ready.json"), "{}")
	writeFile(t, filepath.Join(directory, "klipspringer", "journal", "s0.jsonl"), "{}")

	artifacts, digest, err := observeArtifacts(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(artifacts) != 0 || digest == "" {
		t.Fatalf("harness files counted as artifacts: %+v", artifacts)
	}

	writeFile(t, filepath.Join(directory, "plan.md"), "stage: draft")
	artifacts, withDraft, err := observeArtifacts(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(artifacts) != 1 || artifacts[0].Path != "plan.md" || withDraft == digest {
		t.Fatalf("draft not observed: %+v", artifacts)
	}
	if again, _, _ := observeArtifacts(directory); again != nil && again[0].SHA256 != artifacts[0].SHA256 {
		t.Fatal("artifact digest is not stable for identical bytes")
	}
}

// A checkpoint is the moment the workspace changed. The watcher must journal the
// first change and only the first: a rewrite of the same bytes is not progress.
func TestWatchArtifactsJournalsEachChange(t *testing.T) {
	previous := checkpointInterval
	checkpointInterval = 10 * time.Millisecond
	t.Cleanup(func() { checkpointInterval = previous })

	directory := t.TempDir()
	journalPath := filepath.Join(t.TempDir(), "journal.jsonl")
	journal, err := OpenJournal(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()

	stop := watchArtifacts(context.Background(), journal, Entry{
		RunID: "run-1", StepID: "planned-1", State: "planned", Agent: "agent-planning",
		InstanceRunDir: directory,
	})
	writeFile(t, filepath.Join(directory, "plan.md"), "stage: draft")

	waitFor(t, func() bool { return len(journal.Entries()) == 1 })
	first := journal.Entries()[0]
	if first.Outcome != "progress" || len(first.Artifacts) != 1 || first.Artifacts[0].Path != "plan.md" {
		t.Fatalf("first checkpoint: %+v", first)
	}
	if first.State != "planned" || first.StepID != "planned-1" || first.RunID != "run-1" {
		t.Fatalf("checkpoint lost its identity: %+v", first)
	}

	// Same bytes again: no second record.
	writeFile(t, filepath.Join(directory, "plan.md"), "stage: draft")
	time.Sleep(50 * time.Millisecond)
	if len(journal.Entries()) != 1 {
		t.Fatalf("an unchanged artifact produced another checkpoint: %d", len(journal.Entries()))
	}

	// Different bytes: a second record with a new digest.
	writeFile(t, filepath.Join(directory, "plan.md"), "stage: done")
	waitFor(t, func() bool { return len(journal.Entries()) == 2 })
	if journal.Entries()[1].Artifacts[0].SHA256 == first.Artifacts[0].SHA256 {
		t.Fatal("the rewritten artifact carries the old digest")
	}
	stop()
}

func waitFor(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if done() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

// A re-entered state must be told what the previous attempt left, with digests,
// rather than being left to rediscover it by re-reading the repository.
func TestPreviousArtifactsFeedTheResumeSection(t *testing.T) {
	runDir := t.TempDir()
	writeFile(t, filepath.Join(runDir, "steps", "planned-1", "plan.md"), "stage: draft")
	writeFile(t, filepath.Join(runDir, "steps", "planned-1", "prompt.txt"), "harness")
	writeFile(t, filepath.Join(runDir, "steps", "planned-2", "prompt.txt"), "harness")

	if artifacts, directory := previousArtifacts(runDir, "planned", 1); artifacts != nil || directory != "" {
		t.Fatalf("a first visit must not resume: %+v", artifacts)
	}
	artifacts, directory := previousArtifacts(runDir, "planned", 2)
	if len(artifacts) != 1 || artifacts[0].Path != "plan.md" {
		t.Fatalf("previous artifacts: %+v", artifacts)
	}
	section := resumeSection("planned", artifacts, directory)
	for _, want := range []string{"Work a previous attempt left", artifacts[0].SHA256, "Do not restart the investigation"} {
		if !strings.Contains(section, want) {
			t.Fatalf("resume section is missing %q:\n%s", want, section)
		}
	}
	// The path, not just the basename: the step is told to write in its own
	// instance directory, so a bare name sends the agent looking there (#8363).
	if want := filepath.Join(directory, "plan.md"); !strings.Contains(section, want) {
		t.Fatalf("resume section does not name %q:\n%s", want, section)
	}
	if strings.Contains(section, "prompt.txt") {
		t.Fatal("the resume section named a harness file")
	}
}

// A reply that says it is a draft is progress, not evidence. Accepting it would
// report unfinished work as delivered.
func TestRefuseDraft(t *testing.T) {
	if err := refuseDraft([]byte(`{"stage":"draft","plan":{}}`)); err == nil || !strings.Contains(err.Error(), "stage=draft") {
		t.Fatalf("a draft reply was accepted: %v", err)
	}
	if err := refuseDraft([]byte(`{"stage":"done","plan":{}}`)); err != nil {
		t.Fatalf("a finished reply was refused: %v", err)
	}
	if err := refuseDraft([]byte(`{"plan":{}}`)); err != nil {
		t.Fatalf("a reply without a stage was refused: %v", err)
	}
}

// A progress record in the journal must not change the walk: it is a checkpoint,
// not a visit, and a resume that counted it would refuse the next step.
func TestAProgressRecordDoesNotDisturbResume(t *testing.T) {
	fixture := newFixture(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("delivered-1", "delivery.recorded", "artifact-delivered.json"),
	})
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err != nil {
		t.Fatal(err)
	}
	journal, err := OpenJournal(filepath.Join(outcome.RunDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Append(Entry{
		RunID: "run-observed", StepID: "selected-1", State: "selected", Agent: "agent-planning",
		Outcome: "progress", Artifacts: []Artifact{{Path: "plan.md", Bytes: 12, SHA256: "abc"}},
	}); err != nil {
		t.Fatal(err)
	}
	journal.Close()

	resumed, err := Run(context.Background(), fixture.options(outcome.RoutePath))
	if err != nil {
		t.Fatalf("resume refused a journal holding a progress record: %v", err)
	}
	if resumed.Stopped != "" {
		t.Fatalf("resume stopped: %+v", resumed)
	}
}
