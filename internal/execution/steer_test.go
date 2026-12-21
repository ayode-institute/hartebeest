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
)

// steerRun builds a run directory whose single step is live: the ready file
// names this very process, so the liveness check has something real to find.
func steerRun(t *testing.T) (string, string) {
	t.Helper()
	runDir := t.TempDir()
	planning := map[string]any{
		"version": 1, "runId": "run-steer",
		"configPath": "/tmp/config.json", "machinePath": "/tmp/machine.json",
		"cwd": "/tmp", "sassabyRoot": "/tmp",
	}
	body, _ := json.Marshal(planning)
	if err := os.WriteFile(filepath.Join(runDir, "planning.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	steps := filepath.Join(runDir, "steps", "planned-1")
	if err := os.MkdirAll(steps, 0o700); err != nil {
		t.Fatal(err)
	}
	ready, _ := json.Marshal(map[string]any{
		"url": "http://127.0.0.1:1", "sessionID": "ses_live", "pid": os.Getpid(),
	})
	if err := os.WriteFile(filepath.Join(steps, "ready.json"), ready, 0o600); err != nil {
		t.Fatal(err)
	}
	argsPath := filepath.Join(t.TempDir(), "args.txt")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsPath + "\necho '{\"sessionID\":\"ses_live\",\"inboxID\":\"msg_steer\",\"interrupted\":false}'\n"
	binary := filepath.Join(t.TempDir(), "klipspringer")
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return runDir, binary
}

// A steer must leave a durable trace: the instruction, its digest, the inbox
// item, and which step it addressed.
func TestSteerJournalsTheIntervention(t *testing.T) {
	runDir, binary := steerRun(t)
	result, err := Steer(context.Background(), SteerOptions{
		RunDir: runDir, Text: "write the plan now", Klipspringer: binary,
	})
	if err != nil {
		t.Fatalf("steer refused: %v", err)
	}
	if result.StepID != "planned-1" || result.InboxID != "msg_steer" || result.SessionID != "ses_live" {
		t.Fatalf("result: %+v", result)
	}
	journal, err := OpenJournalRead(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var row *Entry
	for _, entry := range journal.Entries() {
		if entry.Outcome == "steer" {
			copy := entry
			row = &copy
		}
	}
	if row == nil || row.Steer == nil {
		t.Fatalf("no steer row: %+v", journal.Entries())
	}
	if row.StepID != "planned-1" || row.RunID != "run-steer" || row.Steer.InboxID != "msg_steer" {
		t.Fatalf("steer row: %+v", row)
	}
	if row.Steer.Text != "write the plan now" || row.Steer.TextDigest == "" {
		t.Fatalf("steer row lost the instruction: %+v", row.Steer)
	}
}

// The steer command must reach Klipspringer with the ready file and the text,
// and must not ask for an interrupt unless it was asked for.
func TestSteerPassesTheInstanceAndText(t *testing.T) {
	runDir, binary := steerRun(t)
	argsPath := ""
	if _, err := Steer(context.Background(), SteerOptions{RunDir: runDir, Text: "hello", Klipspringer: binary}); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(t.TempDir())
	_ = entries
	// The script wrote its argv next to itself; find it by re-reading the run's
	// journal is not enough, so the path is recovered from the script's content.
	script, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(script))
	for _, field := range fields {
		if strings.HasSuffix(field, "args.txt") {
			argsPath = field
		}
	}
	if argsPath == "" {
		t.Fatal("fixture script did not name its argument file")
	}
	body, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(string(body))
	joined := strings.Join(lines, " ")
	for _, want := range []string{"steer", "--ready-file", "ready.json", "--text", "hello"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("klipspringer was not told %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "--interrupt") {
		t.Fatalf("an interrupt was requested without being asked for: %s", joined)
	}
}

func TestSteerRefusesWithoutALiveInstance(t *testing.T) {
	runDir, binary := steerRun(t)
	if err := os.Remove(filepath.Join(runDir, "steps", "planned-1", "ready.json")); err != nil {
		t.Fatal(err)
	}
	_, err := Steer(context.Background(), SteerOptions{RunDir: runDir, Text: "hello", Klipspringer: binary})
	if err == nil || !strings.Contains(err.Error(), "no live step instance") {
		t.Fatalf("a stopped run accepted a steer: %v", err)
	}
}

// The reader's tolerance is scoped: a steer recorded before the instance started
// belongs to an earlier visit and must not excuse an interruption now.
func TestSteeredSinceIsScopedToTheInstance(t *testing.T) {
	runDir, _ := steerRun(t)
	path := filepath.Join(runDir, "journal.jsonl")
	journal, err := OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-time.Hour)
	if err := journal.Append(Entry{RunID: "run-steer", StepID: "planned-1", State: "planned",
		Outcome: "steer", Steer: &SteerRecord{InboxID: "old"}, At: before.Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	journal.Close()
	if steeredSince(path, "planned-1", time.Now().Add(-time.Minute)) {
		t.Fatal("an hour-old steer excused a new instance's interruption")
	}
	if !steeredSince(path, "planned-1", before.Add(-time.Minute)) {
		t.Fatal("a steer inside the window was not seen")
	}
	if steeredSince(path, "implemented-1", before.Add(-time.Minute)) {
		t.Fatal("a steer for another step counted")
	}
}

// A steer is most useful on a RUNNING step, and a running step holds its journal's
// writer lock. Requiring that lock made the one lever for correcting a live step
// unusable on a live step: the delivery happened and the record failed, so the caller
// saw a refusal for a steer that had already landed.
func TestSteerRecordsBesideTheJournalWhenTheRunHoldsIt(t *testing.T) {
	runDir, binary := steerRun(t)
	held, err := OpenJournal(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	result, err := Steer(context.Background(), SteerOptions{
		RunDir: runDir, Text: "resolve F-new-1 with the owner's decision", Klipspringer: binary,
	})
	if err != nil {
		t.Fatalf("a live-run steer was refused: %v", err)
	}
	if result.Recorded != filepath.Join(runDir, steerSidecar) {
		t.Fatalf("recorded in %q, want the sidecar", result.Recorded)
	}
	body, err := os.ReadFile(filepath.Join(runDir, steerSidecar))
	if err != nil {
		t.Fatalf("the sidecar was not written: %v", err)
	}
	if !strings.Contains(string(body), "resolve F-new-1") {
		t.Fatalf("the sidecar does not carry the instruction: %s", body)
	}
	if !strings.Contains(string(body), `"outcome":"steer"`) {
		t.Fatalf("the sidecar is not a journal entry: %s", body)
	}
}

// A live plan has no planning receipt yet; a steer by ready file must still be
// delivered, and it says the delivery is unrecorded rather than inventing one.
func TestSteerReadyFileDeliversBeforeThePlanningReceiptExists(t *testing.T) {
	runDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(runDir, "launch.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	readyPath := filepath.Join(runDir, "ready.json")
	ready, _ := json.Marshal(map[string]any{
		"url": "http://127.0.0.1:1", "sessionID": "ses_plan", "pid": os.Getpid(),
	})
	if err := os.WriteFile(readyPath, ready, 0o600); err != nil {
		t.Fatal(err)
	}
	argsPath := filepath.Join(t.TempDir(), "args.txt")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsPath + "\necho '{\"sessionID\":\"ses_plan\",\"inboxID\":\"msg_plan\",\"interrupted\":false}'\n"
	binary := filepath.Join(t.TempDir(), "klipspringer")
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	result, err := SteerReadyFile(context.Background(), SteerOptions{
		RunDir: runDir, ReadyFile: readyPath, StepID: "planning-1", Text: "finish the route",
		Klipspringer: binary,
	})
	if err != nil {
		t.Fatalf("steer refused: %v", err)
	}
	if result.StepID != "planning-1" || result.InboxID != "msg_plan" || result.Recorded != "" {
		t.Fatalf("result: %+v", result)
	}
	args, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(args), "--ready-file\n"+readyPath+"\n") {
		t.Fatalf("klipspringer args = %q", args)
	}
	if _, err := os.Stat(filepath.Join(runDir, "journal.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("a live plan gained a journal: %v", err)
	}
}

// Once the run has a planning receipt, the same ready-file path records the
// steer exactly as the run-scoped command does.
func TestSteerReadyFileRecordsWhenTheRunHasAReceipt(t *testing.T) {
	runDir, binary := steerRun(t)
	readyPath := filepath.Join(runDir, "steps", "planned-1", "ready.json")
	result, err := SteerReadyFile(context.Background(), SteerOptions{
		RunDir: runDir, ReadyFile: readyPath, StepID: "planned-1", Text: "write the plan now",
		Klipspringer: binary,
	})
	if err != nil {
		t.Fatalf("steer refused: %v", err)
	}
	if result.Recorded == "" {
		t.Fatalf("result was not recorded: %+v", result)
	}
	journal, err := OpenJournalRead(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range journal.Entries() {
		if entry.Outcome == "steer" && entry.StepID == "planned-1" && entry.Steer != nil {
			found = true
		}
	}
	if !found {
		t.Fatalf("no steer row: %+v", journal.Entries())
	}
}

// A receipt that exists but cannot be read is a fault, not a live plan: the
// steer must be refused before delivery rather than silently downgraded.
func TestSteerReadyFileRefusesACorruptReceipt(t *testing.T) {
	runDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(runDir, "launch.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	readyPath := filepath.Join(runDir, "ready.json")
	ready, _ := json.Marshal(map[string]any{
		"url": "http://127.0.0.1:1", "sessionID": "ses_corrupt", "pid": os.Getpid(),
	})
	if err := os.WriteFile(readyPath, ready, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "planning.json"), []byte("{not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	argsPath := filepath.Join(t.TempDir(), "args.txt")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsPath + "\necho '{\"sessionID\":\"ses_corrupt\",\"inboxID\":\"msg\",\"interrupted\":false}'\n"
	binary := filepath.Join(t.TempDir(), "klipspringer")
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := SteerReadyFile(context.Background(), SteerOptions{
		RunDir: runDir, ReadyFile: readyPath, StepID: "planning-1", Text: "finish",
		Klipspringer: binary,
	}); err == nil {
		t.Fatal("a corrupt receipt was accepted")
	}
	if _, err := os.Stat(argsPath); !os.IsNotExist(err) {
		t.Fatalf("the steer was delivered before the refusal: %v", err)
	}
}
