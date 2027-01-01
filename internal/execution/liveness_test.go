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

const testInstance = "instance-fixture"

func writeCollection(t *testing.T, leaf, name string, rows ...string) {
	t.Helper()
	if err := os.MkdirAll(leaf, 0o700); err != nil {
		t.Fatal(err)
	}
	body := strings.Join(rows, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(leaf, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The instance's own record is what the reader obeys, counters and all.
func TestLivenessDeclarationReadsTheNewestRow(t *testing.T) {
	leaf := t.TempDir()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	writeCollection(t, leaf, "@liveness",
		`{"v":1,"ts":"2026-12-05T04:40:00Z","state":"thinking","verdict":"working","instance":"instance-fixture"}`,
		`{"v":1,"ts":"`+now+`","state":"tool_input","progressSeq":412,"lastProgressAt":"`+now+`","idleMs":1100,"verdict":"working","instance":"instance-fixture","sinceStart":{"reasoningChars":10963,"contentChars":0,"toolArgChars":2216,"endedToolCalls":6,"turns":0}}`)
	declaration, ok := livenessDeclaration(leaf, "", "", testInstance)(context.Background())
	if !ok {
		t.Fatal("a published record produced no declaration")
	}
	if declaration.Verdict != "working" || declaration.Idle != 1100*time.Millisecond {
		t.Fatalf("declaration = %+v", declaration)
	}
	for _, want := range []string{"reasoning 10963", "toolArgs 2216", "endedToolCalls 6", "turns 0"} {
		if !strings.Contains(declaration.Evidence, want) {
			t.Fatalf("evidence %q does not carry %q", declaration.Evidence, want)
		}
	}
}

// A stale record means the writer is delayed, not that the agent is dead. With
// no supervisor evidence of death the reader produces no declaration and lets
// the reply/activity window decide; the supervisor can still establish death.
func TestLivenessDeclarationTreatsAStaleRecordAsFallback(t *testing.T) {
	leaf := t.TempDir()
	old := time.Now().Add(-5 * livenessStale).UTC().Format(time.RFC3339Nano)
	writeCollection(t, leaf, "@liveness",
		`{"v":1,"ts":"`+old+`","state":"thinking","verdict":"working","instance":"instance-fixture","idleMs":100}`)
	if declaration, ok := livenessDeclaration(leaf, "", "", testInstance)(context.Background()); ok {
		t.Fatalf("a stale record with no supervisor evidence produced %+v", declaration)
	}

	// A live supervisor does not turn the stale row into a dead declaration.
	writeCollection(t, leaf, "@supervision",
		`{"v":1,"ts":"`+time.Now().UTC().Format(time.RFC3339Nano)+`","alive":true,"instance":"instance-fixture"}`)
	if declaration, ok := livenessDeclaration(leaf, "", "", testInstance)(context.Background()); ok {
		t.Fatalf("a stale record with a live supervisor produced %+v", declaration)
	}

	// The supervisor's proof still wins over the stale row.
	writeCollection(t, leaf, "@supervision",
		`{"v":1,"ts":"`+time.Now().UTC().Format(time.RFC3339Nano)+`","alive":false,"instance":"instance-fixture"}`)
	declaration, ok := livenessDeclaration(leaf, "", "", testInstance)(context.Background())
	if !ok || declaration.Verdict != "dead" {
		t.Fatalf("a stale record with a dead supervisor read as %+v %v", declaration, ok)
	}
	for _, want := range []string{"has not been published", "supervisor"} {
		if !strings.Contains(declaration.Evidence, want) {
			t.Fatalf("the refusal does not say %q: %q", want, declaration.Evidence)
		}
	}
}

// The writer's own dead verdict is evidence of process death even when the row
// is old, and it remains authoritative with no supervisor record.
func TestLivenessDeclarationKeepsAStaleDeadVerdict(t *testing.T) {
	leaf := t.TempDir()
	old := time.Now().Add(-5 * livenessStale).UTC().Format(time.RFC3339Nano)
	writeCollection(t, leaf, "@liveness",
		`{"v":1,"ts":"`+old+`","state":"idle","verdict":"dead","instance":"instance-fixture","idleMs":100}`)
	declaration, ok := livenessDeclaration(leaf, "", "", testInstance)(context.Background())
	if !ok || declaration.Verdict != "dead" {
		t.Fatalf("a stale dead verdict read as %+v %v", declaration, ok)
	}
}

// No single observer is trusted: the supervisor sees the process, and an instance
// that says it is working while its process is gone is dead.
func TestLivenessDeclarationDefersToTheSupervisor(t *testing.T) {
	leaf := t.TempDir()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	writeCollection(t, leaf, "@liveness",
		`{"v":1,"ts":"`+now+`","state":"thinking","verdict":"working","instance":"instance-fixture","idleMs":100}`)
	writeCollection(t, leaf, "@supervision", `{"v":1,"ts":"`+now+`","alive":false,"instance":"instance-fixture"}`)
	declaration, ok := livenessDeclaration(leaf, "", "", testInstance)(context.Background())
	if !ok || declaration.Verdict != "dead" {
		t.Fatalf("a supervised-dead instance read as %+v", declaration)
	}
	if !strings.Contains(declaration.Evidence, "supervisor") {
		t.Fatalf("the refusal does not name the supervisor: %q", declaration.Evidence)
	}
}

// A leaf is shared by a worker and its observers. The declaration must read the
// row of the instance being judged, not whichever instance wrote last.
func TestLivenessDeclarationSelectsItsInstance(t *testing.T) {
	leaf := t.TempDir()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	writeCollection(t, leaf, "@liveness",
		`{"v":1,"ts":"`+now+`","state":"thinking","verdict":"working","instance":"worker-a"}`,
		`{"v":1,"ts":"`+now+`","state":"thinking","verdict":"working","instance":"observer-b"}`)
	writeCollection(t, leaf, "@supervision",
		`{"v":1,"ts":"`+now+`","alive":false,"instance":"observer-b"}`)

	worker, ok := livenessDeclaration(leaf, "", "", "worker-a")(context.Background())
	if !ok || worker.Verdict != "working" {
		t.Fatalf("the worker read the observer's supervisor row: %+v", worker)
	}
	observer, ok := livenessDeclaration(leaf, "", "", "observer-b")(context.Background())
	if !ok || observer.Verdict != "dead" {
		t.Fatalf("the observer did not read its own supervisor row: %+v", observer)
	}
}

// An instance that publishes nothing falls back to the window: silence is never
// evidence of death on its own.
func TestLivenessDeclarationIsAbsentWithoutARecord(t *testing.T) {
	leaf := t.TempDir()
	if _, ok := livenessDeclaration(leaf, "", "", testInstance)(context.Background()); ok {
		t.Fatal("an empty leaf produced a declaration")
	}
	// A run with no leaf has no record to read, and the reply reader is given no
	// declaration at all rather than an empty one.
	if declaration := livenessDeclaration("", "", "", testInstance); declaration != nil {
		if _, ok := declaration(context.Background()); ok {
			t.Fatal("a run with no leaf produced a declaration")
		}
	}
}

// In storage v2 the record is published beside the run's state, not into the
// leaf: the leaf holds the records and the state holds the live snapshot. A
// reader that only looks in the leaf finds nothing, and a dead instance waits
// for the idle window instead of being seen.
func TestLivenessDeclarationReadsTheStateRecord(t *testing.T) {
	leaf := t.TempDir()
	state := t.TempDir()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	writeJSONFile(t, filepath.Join(state, "liveness.json"),
		`{"v":1,"ts":"`+now+`","state":"idle","verdict":"dead","instance":"`+testInstance+`","idleMs":1611}`)
	declaration, ok := livenessDeclaration(leaf, state, "", testInstance)(context.Background())
	if !ok {
		t.Fatal("a state record produced no declaration")
	}
	if declaration.Verdict != "dead" {
		t.Fatalf("declaration = %+v", declaration)
	}

	// A record for another instance says nothing about this one.
	if _, ok := livenessDeclaration(leaf, state, "", "another-instance")(context.Background()); ok {
		t.Fatal("another instance's record was read as this one's")
	}

	// The supervisor's opinion is read from the state too.
	writeJSONFile(t, filepath.Join(state, "supervision.json"),
		`{"instance":"`+testInstance+`","alive":false}`)
	writeJSONFile(t, filepath.Join(state, "liveness.json"),
		`{"v":1,"ts":"`+now+`","state":"tool_input","verdict":"working","instance":"`+testInstance+`","idleMs":100}`)
	declaration, ok = livenessDeclaration(leaf, state, "", testInstance)(context.Background())
	if !ok || declaration.Verdict != "dead" || !strings.Contains(declaration.Evidence, "not alive") {
		t.Fatalf("a supervisor that says the instance is gone = %+v %v", declaration, ok)
	}
}

// writeJSONFile writes one record, as the storage writer does.
func writeJSONFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A tool that is executing is progress: the model stream is silent because the
// tool owns the turn, and a suite may run for twenty minutes. The liveness row
// cannot see that, so the declaration reads the tool lifecycle.
func TestLivenessDeclarationKeepsASubmittedCallWorking(t *testing.T) {
	leaf := t.TempDir()
	state := t.TempDir()
	tools := filepath.Join(t.TempDir(), "tools.jsonl")
	old := time.Now().Add(-30 * time.Minute).UTC().Format(time.RFC3339Nano)
	writeJSONFile(t, filepath.Join(state, "liveness.json"),
		`{"v":1,"ts":"`+time.Now().UTC().Format(time.RFC3339Nano)+`","state":"idle","verdict":"stalled","instance":"`+testInstance+`","idleMs":1200000,"lastProgressAt":"`+old+`"}`)

	// No call: the stalled verdict stands.
	declaration, ok := livenessDeclaration(leaf, state, "", testInstance)(context.Background())
	if !ok || declaration.Verdict != "stalled" {
		t.Fatalf("a silent instance = %+v %v", declaration, ok)
	}

	// A submitted call that has not ended: the instance is executing it.
	writeJSONFile(t, tools, `{"ts":"`+old+`","tool":"api-check_run_specs","phase":"start","callId":"c1","inputBytes":1076}`)
	declaration, ok = livenessDeclaration(leaf, state, tools, testInstance)(context.Background())
	if !ok || declaration.Verdict != "working" || !strings.Contains(declaration.Evidence, "\"api-check_run_specs\" is executing") {
		t.Fatalf("a submitted call = %+v %v", declaration, ok)
	}

	// Once the call ends, the silence is the instance's own again.
	writeJSONFile(t, tools, `{"ts":"`+old+`","tool":"api-check_run_specs","phase":"end","callId":"c1"}`)
	declaration, ok = livenessDeclaration(leaf, state, tools, testInstance)(context.Background())
	if !ok || declaration.Verdict != "stalled" {
		t.Fatalf("an ended call = %+v %v", declaration, ok)
	}
}

// The feed is written under the run's telemetry directory. Reading it from the
// run root is not a loud failure: the file is simply absent, and a tool that has
// been executing for twenty minutes is then declared idle.
func TestToolTelemetryPathFindsThePublishedFeed(t *testing.T) {
	run := t.TempDir()
	if got := toolTelemetryPath(run); got != filepath.Join(run, "tools.jsonl") {
		t.Fatalf("a run with no telemetry = %q", got)
	}
	telemetry := filepath.Join(run, "telemetry")
	if err := os.MkdirAll(telemetry, 0o700); err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(telemetry, "tools.jsonl"), `{"tool":"read","phase":"start","callId":"c1"}`)
	if got := toolTelemetryPath(run); got != filepath.Join(telemetry, "tools.jsonl") {
		t.Fatalf("a published feed = %q", got)
	}
	if got := toolTelemetryPath(""); got != "" {
		t.Fatalf("no run = %q", got)
	}
}

// The feed is shared by every instance in the run. A call is open when THIS
// instance started it and no end row names the same call, even if another
// instance has written rows since.
func TestOpenCallSelectsThisInstancesUnfinishedCall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tools.jsonl")
	body := strings.Join([]string{
		`{"instance":"worker","ts":"2026-12-11T00:29:07Z","tool":"api-check_run_specs","phase":"start","callId":"c1","inputBytes":387}`,
		`{"instance":"observer","ts":"2026-12-11T00:49:31Z","tool":"read","phase":"start","callId":"c9"}`,
		`{"instance":"observer","ts":"2026-12-11T00:49:32Z","tool":"read","phase":"end","callId":"c9","inputBytes":131}`,
	}, "\n") + "\n"
	writeJSONFile(t, path, body)
	if tool, open := openCall(path, "worker"); !open || tool != "api-check_run_specs" {
		t.Fatalf("the worker's open call = %q %v", tool, open)
	}
	if _, open := openCall(path, "observer"); open {
		t.Fatal("an ended call was reported open")
	}
	writeJSONFile(t, path, body+`{"instance":"worker","ts":"2026-12-11T00:50:00Z","tool":"api-check_run_specs","phase":"end","callId":"c1"}`+"\n")
	if _, open := openCall(path, "worker"); open {
		t.Fatal("a closed call was reported open")
	}
}

// Blesbok publishes a deliberate pause as verdict "paused" for as long as the
// process is alive. Hartebeest passes that verdict to the reply reader, but a
// supervisor that reports the process gone still wins.
func TestLivenessDeclarationKeepsPausedUnlessTheSupervisorReportsDead(t *testing.T) {
	leaf := t.TempDir()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	writeCollection(t, leaf, "@liveness",
		`{"v":1,"ts":"`+now+`","state":"paused","verdict":"paused","instance":"instance-fixture","idleMs":100}`)
	declaration, ok := livenessDeclaration(leaf, "", "", testInstance)(context.Background())
	if !ok || declaration.Verdict != "paused" {
		t.Fatalf("a paused record read as %+v %v", declaration, ok)
	}
	writeCollection(t, leaf, "@supervision", `{"v":1,"ts":"`+now+`","alive":false,"instance":"instance-fixture"}`)
	declaration, ok = livenessDeclaration(leaf, "", "", testInstance)(context.Background())
	if !ok || declaration.Verdict != "dead" || !strings.Contains(declaration.Evidence, "supervisor") {
		t.Fatalf("a paused instance the supervisor reports gone read as %+v %v", declaration, ok)
	}
}

// The semantic progress record owns the progress clock: a fresh liveness row's
// stream timestamp cannot make an idle step look active, and the watchdog marker
// is carried as a structured stop reason.
func TestLivenessDeclarationPrefersSemanticProgressAndCarriesWatchdog(t *testing.T) {
	leaf := t.TempDir()
	state := t.TempDir()
	now := time.Now().UTC()
	oldProgress := now.Add(-35 * time.Minute).Format(time.RFC3339Nano)
	writeJSONFile(t, filepath.Join(state, "liveness.json"),
		`{"v":1,"ts":"`+now.Format(time.RFC3339Nano)+`","state":"working","verdict":"working","instance":"`+testInstance+`","idleMs":100,"lastProgressAt":"`+now.Format(time.RFC3339Nano)+`"}`)
	writeJSONFile(t, filepath.Join(state, "progress.json"),
		`{"v":1,"ts":"`+now.Format(time.RFC3339Nano)+`","instance":"`+testInstance+`","progressSeq":4,"lastProgressAt":"`+oldProgress+`","lastProgressKind":"artifact.changed","lastProgressDetail":"plan.json","idleTimeoutMs":1200000,"toolTimeoutMs":2700000}`)
	declaration, ok := livenessDeclaration(leaf, state, "", testInstance)(context.Background())
	if !ok || !declaration.ProgressKnown || declaration.LastProgressKind != "artifact.changed" || declaration.ProgressSeq != 4 {
		t.Fatalf("declaration = %+v %v", declaration, ok)
	}
	if got := declaration.ProgressAt.UTC().Format(time.RFC3339Nano); got != oldProgress {
		t.Fatalf("progress clock = %q, want semantic %q (not the fresh liveness timestamp)", got, oldProgress)
	}
	if declaration.ToolTimeout != 45*time.Minute {
		t.Fatalf("tool timeout = %s, want 45m", declaration.ToolTimeout)
	}
	writeJSONFile(t, filepath.Join(state, "watchdog.json"),
		`{"v":1,"ts":"`+now.Format(time.RFC3339Nano)+`","instance":"`+testInstance+`","reason":"max-duration","detail":"route deadline reached"}`)
	declaration, ok = livenessDeclaration(leaf, state, "", testInstance)(context.Background())
	if !ok || declaration.WatchdogReason != "max-duration" || declaration.WatchdogDetail != "route deadline reached" {
		t.Fatalf("watchdog declaration = %+v %v", declaration, ok)
	}
	// A marker for another instance is not this instance's stop reason.
	writeJSONFile(t, filepath.Join(state, "watchdog.json"),
		`{"v":1,"ts":"`+now.Format(time.RFC3339Nano)+`","instance":"other-instance","reason":"max-duration"}`)
	declaration, _ = livenessDeclaration(leaf, state, "", testInstance)(context.Background())
	if declaration.WatchdogReason != "" {
		t.Fatalf("another instance's watchdog marker leaked: %+v", declaration)
	}
}

// An open tool call is active only inside a bounded execution budget. Past that
// budget the stalled verdict stands and the reply reader records the timeout.
func TestLivenessDeclarationBoundsAnOpenToolCall(t *testing.T) {
	leaf := t.TempDir()
	state := t.TempDir()
	tools := filepath.Join(t.TempDir(), "tools.jsonl")
	now := time.Now().UTC()
	writeJSONFile(t, filepath.Join(state, "liveness.json"),
		`{"v":1,"ts":"`+now.Format(time.RFC3339Nano)+`","state":"idle","verdict":"stalled","instance":"`+testInstance+`","idleMs":1200000}`)
	old := now.Add(-2 * time.Hour).Format(time.RFC3339Nano)
	writeJSONFile(t, tools, `{"ts":"`+old+`","tool":"puppeteer_puku","phase":"start","callId":"c1","inputBytes":42,"instance":"`+testInstance+`"}`)
	declaration, ok := livenessDeclaration(leaf, state, tools, testInstance)(context.Background())
	if !ok || declaration.Verdict != "stalled" {
		t.Fatalf("an open call beyond the tool budget = %+v %v", declaration, ok)
	}
	writeJSONFile(t, tools, `{"ts":"`+now.Add(-5*time.Minute).Format(time.RFC3339Nano)+`","tool":"puppeteer_puku","phase":"start","callId":"c1","inputBytes":42,"instance":"`+testInstance+`"}`)
	declaration, ok = livenessDeclaration(leaf, state, tools, testInstance)(context.Background())
	if !ok || declaration.Verdict != "working" || declaration.OpenTool != "puppeteer_puku" {
		t.Fatalf("an open call inside the tool budget = %+v %v", declaration, ok)
	}
}
