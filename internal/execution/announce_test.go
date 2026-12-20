// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/announcement"
)

func announceForTest(t *testing.T, program, provider, locator string, timeout int) *announcement.Announcement {
	t.Helper()
	body, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	return &announcement.Announcement{
		Provider: provider, Locator: locator, Program: program,
		ProgramSHA256: hex.EncodeToString(sum[:]), TimeoutSeconds: timeout,
	}
}

// The envelope is the contract with whatever announces a transition, so it is
// asserted as data rather than trusted: provider-neutral address, the edge, the
// outcome, and an idempotency key a handler can use to act at most once.
func TestAnnounceFeedsTheEnvelopeAndRecordsTheOutcome(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "hook")
	script := "#!/bin/sh\ncat > \"" + filepath.Join(dir, "envelope.json") + "\"\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Join(dir, "run")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return time.Date(2026, 12, 12, 4, 0, 0, 0, time.UTC) }
	announce(announceForTest(t, program, "github", "owner/project#7", 5), runDir, "run-1", "pull-request-1",
		"pull-request->pull-request-reviewed", "pull-request", "pull-request-reviewed", "completed", now)

	body, err := os.ReadFile(filepath.Join(dir, "envelope.json"))
	if err != nil {
		t.Fatalf("the hook was not run: %v", err)
	}
	var envelope HookEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("envelope is not JSON: %v", err)
	}
	if envelope.Issue.Provider != "github" || envelope.Issue.Locator != "owner/project#7" {
		t.Fatalf("issue = %+v", envelope.Issue)
	}
	if envelope.Edge != "pull-request->pull-request-reviewed" || envelope.From != "pull-request" || envelope.To != "pull-request-reviewed" {
		t.Fatalf("transition = %+v", envelope)
	}
	if envelope.Outcome != "completed" || envelope.Run != "run-1" || envelope.Visit != "pull-request-1" {
		t.Fatalf("identity = %+v", envelope)
	}
	if envelope.IdempotencyKey != "run-1:pull-request-1:pull-request->pull-request-reviewed" {
		t.Fatalf("idempotencyKey = %q", envelope.IdempotencyKey)
	}
	if _, err := os.Stat(filepath.Join(runDir, "hooks", "pull-request-1.json")); err != nil {
		t.Fatalf("no hook record beside the transition: %v", err)
	}
}

// The announcement, not the process environment, decides the provider, locator
// and hook. A GitLab locator is just bytes to Hartebeest.
func TestAnnounceUsesPerIssueBinding(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "hook")
	script := "#!/bin/sh\ncat > \"" + filepath.Join(dir, "envelope.json") + "\"\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	runDir := filepath.Join(dir, "run")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	a := &announcement.Announcement{
		Provider: "gitlab", Locator: "group/project!14", Program: program,
		ProgramSHA256: hex.EncodeToString(sum[:]), TimeoutSeconds: 5,
	}
	announce(a, runDir, "run-1", "planned-1",
		"planned->plan-reviewed", "planned", "plan-reviewed", "completed", time.Now)

	envelopeBody, err := os.ReadFile(filepath.Join(dir, "envelope.json"))
	if err != nil {
		t.Fatalf("the per-issue hook was not run: %v", err)
	}
	var envelope HookEnvelope
	if err := json.Unmarshal(envelopeBody, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Issue.Provider != "gitlab" || envelope.Issue.Locator != "group/project!14" {
		t.Fatalf("issue = %+v", envelope.Issue)
	}
}

func TestAnnounceRefusesAChangedDigest(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "hook")
	if err := os.WriteFile(program, []byte("#!/bin/sh\ntouch \""+filepath.Join(dir, "ran")+"\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Join(dir, "run")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	a := &announcement.Announcement{
		Provider: "github", Locator: "owner/project#7", Program: program,
		ProgramSHA256: "deadbeef", TimeoutSeconds: 5,
	}
	announce(a, runDir, "run-1", "planned-1",
		"planned->plan-reviewed", "planned", "plan-reviewed", "completed", time.Now)
	if _, err := os.Stat(filepath.Join(dir, "ran")); !os.IsNotExist(err) {
		t.Fatal("a hook whose digest changed was executed")
	}
	recordBody, err := os.ReadFile(filepath.Join(runDir, "hooks", "planned-1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]any
	if err := json.Unmarshal(recordBody, &record); err != nil {
		t.Fatal(err)
	}
	if record["error"] == nil {
		t.Fatalf("digest refusal was not recorded: %v", record)
	}
}

// A hook that fails must not undo the transition or take the route down: it is a
// side effect, and the journal already holds the transition.
func TestAnnounceToleratesAFailingHook(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "hook")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nexit 7\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Join(dir, "run")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// The call returning at all is the assertion: announce never panics or blocks
	// past its timeout.
	announce(announceForTest(t, program, "github", "o/p#1", 2), runDir, "r", "v", "a->b", "a", "b", "completed", time.Now)
	body, err := os.ReadFile(filepath.Join(runDir, "hooks", "v.json"))
	if err != nil {
		t.Fatalf("a failed hook left no record: %v", err)
	}
	var record map[string]any
	if err := json.Unmarshal(body, &record); err != nil {
		t.Fatal(err)
	}
	if record["error"] == nil {
		t.Fatalf("the failure was not recorded: %v", record)
	}
}

// A stop is announced through the same envelope, so a board can clear the mark it
// set when the route was entrained. The edge names the halt: <state>->stopped.
func TestAnnounceEndNamesTheHalt(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "hook")
	script := "#!/bin/sh\ncat > \"" + filepath.Join(dir, "envelope.json") + "\"\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Join(dir, "20261212T000000Z-run")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outcome := &Outcome{RunDir: runDir, IssueRef: "owner/project#9", Stopped: "pull-request",
		Announcement: announceForTest(t, program, "github", "owner/project#9", 5),
		Steps:        []StepResult{{StepID: "pull-request-2", State: "pull-request", Status: "stopped"}}}
	AnnounceEnd(Options{}, outcome, nil)

	body, err := os.ReadFile(filepath.Join(dir, "envelope.json"))
	if err != nil {
		t.Fatalf("the stop was not announced: %v", err)
	}
	var envelope HookEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Outcome != "stopped" || envelope.Edge != "pull-request->stopped" || envelope.Visit != "pull-request-2" {
		t.Fatalf("stop envelope = %+v", envelope)
	}
	if envelope.Issue.Locator != "owner/project#9" {
		t.Fatalf("locator = %q", envelope.Issue.Locator)
	}
}

// The machine's negative terminal is an ending too: a route that abandoned does
// not deliver, so the board must clear the mark exactly as it does for a stop.
func TestAnnounceEndNamesTheAbandonment(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "hook")
	script := "#!/bin/sh\ncat > \"" + filepath.Join(dir, "envelope.json") + "\"\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Join(dir, "20261212T000000Z-abandoned")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outcome := &Outcome{RunDir: runDir, IssueRef: "owner/project#11", Terminal: "abandoned",
		Announcement: announceForTest(t, program, "github", "owner/project#11", 5),
		Steps:        []StepResult{{StepID: "abandoned-1", State: "abandoned", Status: "completed"}}}
	AnnounceEnd(Options{}, outcome, nil)
	body, err := os.ReadFile(filepath.Join(dir, "envelope.json"))
	if err != nil {
		t.Fatalf("the abandonment was not announced: %v", err)
	}
	var envelope HookEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Outcome != "abandoned" || envelope.Edge != "abandoned->abandoned" {
		t.Fatalf("abandonment envelope = %+v", envelope)
	}
}

// A delivered route is not announced as an ending: it is a success, and the board
// has already been told what the delivery reached.
func TestAnnounceEndIgnoresADelivery(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "hook")
	script := "#!/bin/sh\ncat > \"" + filepath.Join(dir, "envelope.json") + "\"\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	outcome := &Outcome{RunDir: dir, IssueRef: "owner/project#12", Terminal: "delivered",
		Announcement: announceForTest(t, program, "github", "owner/project#12", 1)}
	AnnounceEnd(Options{}, outcome, nil)
	if _, err := os.Stat(filepath.Join(dir, "envelope.json")); !os.IsNotExist(err) {
		t.Fatalf("a delivered route was announced as an ending: %v", err)
	}
}

// A resumed route is being managed again, and both marks the stop removed must be
// re-asserted without waiting for the re-entered state to complete (#8380): the
// board's entrainment label (announced with outcome "resumed" and the self-edge of
// the state being re-entered) and the console's live link.
func TestResumeAnnouncesItselfAndMarksLive(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "hook")
	if err := os.WriteFile(program, []byte("#!/bin/sh\ncat > \"$1\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Join(dir, "20261213T000000Z-resume")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	envelopePath := filepath.Join(dir, "resumed.json")
	if err := os.WriteFile(program, []byte("#!/bin/sh\ncat > \""+envelopePath+"\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	announce(announceForTest(t, program, "github", "owner/project#8380", 5), runDir, "run-resume", "planned-2",
		"planned->planned", "planned", "planned", "resumed", time.Now)
	body, err := os.ReadFile(envelopePath)
	if err != nil {
		t.Fatalf("the resume was not announced: %v", err)
	}
	var envelope HookEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Outcome != "resumed" || envelope.Edge != "planned->planned" {
		t.Fatalf("resume envelope = %+v", envelope)
	}
	if envelope.From != "planned" || envelope.To != "planned" {
		t.Fatalf("resume envelope states = %q->%q", envelope.From, envelope.To)
	}
}
