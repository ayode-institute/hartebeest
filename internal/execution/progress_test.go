// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/reply"
)

func readProgressRecord(t *testing.T, stateDir string) ProgressRecord {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(stateDir, "progress.json"))
	if err != nil {
		t.Fatal(err)
	}
	var record ProgressRecord
	if err := json.Unmarshal(body, &record); err != nil {
		t.Fatalf("progress.json: %v\n%s", err, body)
	}
	return record
}

func TestProgressTrackerCountsOnlyActualProgress(t *testing.T) {
	previous := progressEvery
	progressEvery = time.Hour
	t.Cleanup(func() { progressEvery = previous })

	stateDir := t.TempDir()
	toolsPath := filepath.Join(t.TempDir(), "tools.jsonl")
	clock := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	planning := planningRecord{RunID: "run-1", IssueRef: "owner/project#1"}
	entry := Entry{RunID: "run-1", StepID: "planning-1", State: "planning", Agent: "agent-planning"}
	deadline := clock.Add(2 * time.Hour)
	tracker, stop := startProgressTracker(context.Background(), planning, entry, "instance-1", entry.Agent,
		toolsPath, stateDir, 20*time.Minute, 45*time.Minute, deadline, now)
	defer stop()

	record := readProgressRecord(t, stateDir)
	if record.ProgressSeq != 0 || record.Instance != "instance-1" || record.LastProgressKind != "" {
		t.Fatalf("initial progress = %+v", record)
	}
	if record.MaxDurationAt == "" || record.TimeoutReason != "idle-timeout" {
		t.Fatalf("initial deadlines = %+v", record)
	}

	// A heartbeat/refresh alone never advances progress.
	clock = clock.Add(time.Minute)
	tracker.poll()
	record = readProgressRecord(t, stateDir)
	if record.ProgressSeq != 0 || !strings.HasPrefix(record.LastProgressAt, "2026-12-06T12:00:00") {
		t.Fatalf("heartbeat advanced progress = %+v", record)
	}

	// Changed artifacts are actual progress.
	clock = clock.Add(time.Minute)
	tracker.NoteArtifacts([]Artifact{{Path: "plan.json", Bytes: 10, SHA256: "abc"}})
	record = readProgressRecord(t, stateDir)
	if record.ProgressSeq != 1 || record.LastProgressKind != "artifact.changed" || !strings.Contains(record.LastProgressDetail, "plan.json") {
		t.Fatalf("artifact progress = %+v", record)
	}

	// A tool start opens a call but is not progress; tool end is progress.
	write := func(line string) {
		t.Helper()
		file, err := os.OpenFile(toolsPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.WriteString(line + "\n"); err != nil {
			file.Close()
			t.Fatal(err)
		}
		_ = file.Close()
	}
	started := clock.Format(time.RFC3339Nano)
	write(`{"instance":"instance-1","ts":"` + started + `","tool":"shell","phase":"start","callId":"c1"}`)
	tracker.poll()
	record = readProgressRecord(t, stateDir)
	if record.ProgressSeq != 1 || record.OpenTool != "shell" || record.OpenToolStartedAt == "" {
		t.Fatalf("tool start progress = %+v", record)
	}
	if record.TimeoutAt != clock.Add(45*time.Minute).Format(time.RFC3339Nano) {
		t.Fatalf("open tool timeoutAt = %q, want openStart+45m", record.TimeoutAt)
	}
	clock = clock.Add(time.Minute)
	ended := clock.Format(time.RFC3339Nano)
	write(`{"instance":"instance-1","ts":"` + ended + `","tool":"shell","phase":"end","callId":"c1"}`)
	tracker.poll()
	record = readProgressRecord(t, stateDir)
	if record.ProgressSeq != 2 || record.LastProgressKind != "tool.completed" || record.OpenTool != "" {
		t.Fatalf("tool end progress = %+v", record)
	}

	// An increase in completed turns is progress, with stream activity kept
	// separately as diagnostic detail.
	clock = clock.Add(time.Minute)
	liveness := `{"ts":"` + clock.Format(time.RFC3339Nano) + `","instance":"instance-1","lastActivityAt":"` + clock.Add(-time.Second).Format(time.RFC3339Nano) + `","sinceStart":{"turns":1}}`
	if err := os.WriteFile(filepath.Join(stateDir, "liveness.json"), []byte(liveness), 0600); err != nil {
		t.Fatal(err)
	}
	tracker.poll()
	record = readProgressRecord(t, stateDir)
	if record.ProgressSeq != 3 || record.LastProgressKind != "turn.completed" || record.LastActivityAt == "" {
		t.Fatalf("turn progress = %+v", record)
	}

	// Eland's watchdog marker is surfaced as a structured deadline.
	if err := os.WriteFile(filepath.Join(stateDir, "watchdog.json"),
		[]byte(`{"v":1,"instance":"instance-1","reason":"max-duration","detail":"watchdog fired"}`), 0600); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Second)
	tracker.poll()
	record = readProgressRecord(t, stateDir)
	if record.TimeoutReason != "max-duration" || record.TimeoutAt != clock.Format(time.RFC3339Nano) {
		t.Fatalf("watchdog progress = %+v", record)
	}
}

func TestSuspensionForCausePreservesStructuredTimeoutReason(t *testing.T) {
	instanceDir := t.TempDir()
	for _, test := range []struct {
		reason string
		want   string
	}{
		{"idle-timeout", ReasonIdleTimeout},
		{"max-duration", ReasonMaxDuration},
	} {
		cause := infrastructure(&reply.TimeoutError{Reason: test.reason, Detail: "semantic detail"})
		suspension := suspensionForCause(cause.Error(), cause, instanceDir)
		if suspension.Reason != test.want || suspension.Finding != "semantic detail" {
			t.Fatalf("suspension = %+v, want reason %q", suspension, test.want)
		}
	}
}

func TestWatchdogReasonIsRecognisedByWorkflowValidation(t *testing.T) {
	for _, reason := range []string{ReasonIdleTimeout, ReasonMaxDuration} {
		record := WorkflowRecord{State: "planning", StateKind: "work", Status: StatusSuspended,
			Suspension: &Suspension{Reason: reason, Since: time.Now().UTC().Format(time.RFC3339Nano)}}
		record.V, record.Run = 2, "run-1"
		// DecodeWorkflowRecord is the shared validation path: round-trip a record
		// with the new reason and ensure it is accepted.
		encoded, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeWorkflowRecord(encoded); err != nil {
			t.Fatalf("reason %q refused: %v", reason, err)
		}
	}
}
