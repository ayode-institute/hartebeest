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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/lifecycle"
)

func successfulLifecycleReplies() []string {
	return []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}
}

func addLifecyclePacket(t *testing.T, root, agent string, bodies map[string]string) {
	t.Helper()
	dir := filepath.Join(root, "roles", agent)
	manifestPath := filepath.Join(dir, "manifest.json")
	var manifest map[string]any
	if err := json.Unmarshal(mustRead(t, manifestPath), &manifest); err != nil {
		t.Fatal(err)
	}
	files := manifest["files"].([]any)
	for _, name := range lifecycle.ScriptNames {
		body, ok := bodies[name]
		if !ok {
			continue
		}
		body = strings.ReplaceAll(body, "$FAKE_RUN_DIR", root)
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o700); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(body))
		files = append(files, map[string]any{
			"id": strings.TrimSuffix(name, ".sh"), "source": "packet", "path": name,
			"sha256": hex.EncodeToString(sum[:]),
		})
	}
	manifest["files"] = files
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, append(encoded, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

func lifecycleFixture(t *testing.T, replies []string, agent string, bodies map[string]string) *runFixture {
	t.Helper()
	return newFixtureWithPrepare(t, replies, "", "", func(t *testing.T, root, _ string) {
		addLifecyclePacket(t, root, agent, bodies)
	})
}

func lifecycleJournal(t *testing.T, outcome *Outcome) []Entry {
	t.Helper()
	journal, err := OpenJournalRead(outcome.JournalPath)
	if err != nil {
		t.Fatal(err)
	}
	return journal.Entries()
}

func lifecycleRows(entries []Entry, outcome string) []Entry {
	var rows []Entry
	for _, entry := range entries {
		if entry.Outcome == outcome {
			rows = append(rows, entry)
		}
	}
	return rows
}

func lifecycleMarker(work, name string) string { return filepath.Join(work, name) }

func TestEnvironmentAndInitRunBeforeTheAgentAndDeinitAfterTheStop(t *testing.T) {
	var work string
	fixture := lifecycleFixture(t, successfulLifecycleReplies(), "implementer", map[string]string{
		lifecycle.EnvironmentScript: "export LIFECYCLE_ORDER=yes\n",
		lifecycle.InitScript:        "test ! -e \"$FAKE_RUN_DIR/agent-stopped\"; printf started > \"$FAKE_RUN_DIR/init-marker\"\n",
		lifecycle.DeinitScript:      "test -e \"$FAKE_RUN_DIR/init-marker\"; printf stopped > \"$FAKE_RUN_DIR/deinit-marker\"\n",
	})
	work = filepath.Dir(fixture.config)
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err != nil || outcome.Terminal != "closed" {
		t.Fatalf("Run: %+v, %v", outcome, err)
	}
	for _, name := range []string{"init-marker", "deinit-marker"} {
		if _, err := os.Stat(lifecycleMarker(work, name)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	entries := lifecycleJournal(t, outcome)
	deinit, completed := -1, -1
	for i, entry := range entries {
		if entry.StepID == "implemented-1" && entry.Outcome == "lifecycle.deinit" {
			deinit = i
		}
		if entry.StepID == "implemented-1" && entry.Outcome == "completed" {
			completed = i
		}
	}
	if deinit < 0 || completed < 0 || deinit > completed {
		t.Fatalf("deinit/completed order = %d/%d", deinit, completed)
	}
}

func lifecycleFailureFixture(t *testing.T, bodies map[string]string) *runFixture {
	t.Helper()
	return lifecycleFixture(t, successfulLifecycleReplies(), "implementer", bodies)
}

func TestAnEnvironmentSourceFailureStopsBeforeInitAndLaunch(t *testing.T) {
	fixture := newFixtureWithPrepare(t, successfulLifecycleReplies(), "", "", func(t *testing.T, root, _ string) {
		addLifecyclePacket(t, root, "implementer", map[string]string{
			lifecycle.EnvironmentScript: "printf synthetic-source-output; exit 7\n",
			lifecycle.InitScript:        "printf ran > \"" + filepath.Join(root, "init-ran") + "\"\n",
		})
	})
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err == nil || outcome.Stopped != "implemented-1" {
		t.Fatalf("Run = %+v, %v", outcome, err)
	}
	if _, statErr := os.Stat(filepath.Join(rootFromPlan(t, fixture), "steps", "implemented-1", "ready.json")); !os.IsNotExist(statErr) {
		t.Fatalf("agent launched: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(filepath.Dir(fixture.config), "init-ran")); !os.IsNotExist(statErr) {
		t.Fatalf("init ran: %v", statErr)
	}
	rows := lifecycleRows(lifecycleJournal(t, outcome), "lifecycle.environment")
	if len(rows) != 1 || rows[0].Lifecycle.Status == 0 || rows[0].Lifecycle.Stdout.SHA256 == "" || strings.Contains(rows[0].Reason, "synthetic-source-output") {
		t.Fatalf("environment rows = %+v", rows)
	}
}

func rootFromPlan(t *testing.T, fixture *runFixture) string {
	t.Helper()
	return filepath.Dir(fixture.planning)
}

func TestAnEnvironmentSourceTimeoutStopsBeforeInitAndLaunch(t *testing.T) {
	fixture := lifecycleFailureFixture(t, map[string]string{
		lifecycle.EnvironmentScript: "sleep 30\n",
		lifecycle.InitScript:        "printf ran > \"$FAKE_RUN_DIR/init-ran\"\n",
		lifecycle.DeinitScript:      "printf ran > \"$FAKE_RUN_DIR/deinit-ran\"\n",
	})
	options := fixture.options(fixture.planning)
	options.LifecycleTimeouts.Environment = 50 * time.Millisecond
	options.LifecycleTimeouts.Grace = 10 * time.Millisecond
	outcome, err := Run(context.Background(), options)
	if err == nil {
		t.Fatal("source timeout completed")
	}
	for _, name := range []string{"init-ran", "deinit-ran"} {
		if _, statErr := os.Stat(lifecycleMarker(filepath.Dir(fixture.config), name)); !os.IsNotExist(statErr) {
			t.Errorf("%s ran: %v", name, statErr)
		}
	}
	rows := lifecycleRows(lifecycleJournal(t, outcome), "lifecycle.environment")
	if len(rows) != 1 || !rows[0].Lifecycle.TimedOut {
		t.Fatalf("rows = %+v", rows)
	}
	if _, statErr := os.Stat(filepath.Join(filepath.Dir(fixture.planning), "steps", "implemented-1", "ready.json")); !os.IsNotExist(statErr) {
		t.Fatalf("ready exists: %v", statErr)
	}
}

func TestAnInitFailureStopsBeforeAnyAgent(t *testing.T) {
	fixture := lifecycleFailureFixture(t, map[string]string{
		lifecycle.InitScript:   "printf synthetic-init-output; printf synthetic-init-error >&2; exit 9\n",
		lifecycle.DeinitScript: "printf cleaned > \"$FAKE_RUN_DIR/deinit-ran\"\n",
	})
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err == nil {
		t.Fatal("init failure completed")
	}
	if _, statErr := os.Stat(filepath.Join(filepath.Dir(fixture.planning), "steps", "implemented-1", "ready.json")); !os.IsNotExist(statErr) {
		t.Fatalf("ready exists: %v", statErr)
	}
	rows := lifecycleRows(lifecycleJournal(t, outcome), "lifecycle.init")
	if len(rows) != 1 || rows[0].Lifecycle.Status != 9 || rows[0].Lifecycle.Stdout.Bytes == 0 || rows[0].Lifecycle.Stderr.Bytes == 0 || strings.Contains(rows[0].Reason, "synthetic-init") {
		t.Fatalf("init rows = %+v", rows)
	}
	if _, statErr := os.Stat(lifecycleMarker(filepath.Dir(fixture.config), "deinit-ran")); statErr != nil {
		t.Fatalf("deinit did not run: %v", statErr)
	}
}

func TestAnInitTimeoutStopsBeforeAnyAgentAndRunsDeinit(t *testing.T) {
	fixture := lifecycleFailureFixture(t, map[string]string{
		lifecycle.InitScript:   "sleep 30\n",
		lifecycle.DeinitScript: "printf cleaned > \"$FAKE_RUN_DIR/deinit-ran\"\n",
	})
	options := fixture.options(fixture.planning)
	options.LifecycleTimeouts.Init = 50 * time.Millisecond
	options.LifecycleTimeouts.Grace = 10 * time.Millisecond
	outcome, err := Run(context.Background(), options)
	if err == nil {
		t.Fatal("init timeout completed")
	}
	rows := lifecycleRows(lifecycleJournal(t, outcome), "lifecycle.init")
	if len(rows) != 1 || !rows[0].Lifecycle.TimedOut {
		t.Fatalf("init rows = %+v", rows)
	}
	if len(lifecycleRows(lifecycleJournal(t, outcome), "lifecycle.deinit")) != 1 {
		t.Fatal("deinit was not journaled")
	}
	if _, statErr := os.Stat(lifecycleMarker(filepath.Dir(fixture.config), "deinit-ran")); statErr != nil {
		t.Fatalf("deinit marker: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(filepath.Dir(fixture.planning), "steps", "implemented-1", "ready.json")); !os.IsNotExist(statErr) {
		t.Fatalf("ready exists: %v", statErr)
	}
}

func TestADeinitFailureIsRecordedAndDoesNotFailTheStep(t *testing.T) {
	fixture := lifecycleFailureFixture(t, map[string]string{
		lifecycle.InitScript:   "exit 0\n",
		lifecycle.DeinitScript: "exit 12\n",
	})
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err != nil || outcome.Terminal != "closed" {
		t.Fatalf("Run = %+v, %v", outcome, err)
	}
	rows := lifecycleRows(lifecycleJournal(t, outcome), "lifecycle.deinit")
	if len(rows) != 1 || rows[0].Lifecycle.Status != 12 || rows[0].Reason == "" {
		t.Fatalf("deinit rows = %+v", rows)
	}
}

func TestTheHookDeltaReachesTheLaunchedProcessAndTheEnvelope(t *testing.T) {
	fixture := lifecycleFailureFixture(t, map[string]string{
		lifecycle.EnvironmentScript: "export LIFECYCLE_EXECUTION_MARKER=execution-marker-value\n",
		lifecycle.InitScript:        "test \"$LIFECYCLE_EXECUTION_MARKER\" = execution-marker-value\n",
		lifecycle.DeinitScript:      "test \"$LIFECYCLE_EXECUTION_MARKER\" = execution-marker-value\n",
	})
	options := fixture.options(fixture.planning)
	options.Env = append(options.Env, "HARTEBEEST_FAKE_DIGEST_VARIABLE=LIFECYCLE_EXECUTION_MARKER")
	_, err := Run(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	ready := mustRead(t, filepath.Join(filepath.Dir(fixture.planning), "steps", "implemented-1", "ready.json"))
	var document map[string]any
	if err := json.Unmarshal(ready, &document); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("execution-marker-value"))
	if document["lifecycleDigest"] != hex.EncodeToString(sum[:]) {
		t.Fatalf("ready digest = %v", document["lifecycleDigest"])
	}
	launch := mustRead(t, filepath.Join(filepath.Dir(fixture.planning), "steps", "implemented-1", "launch.json"))
	if strings.Count(string(launch), "LIFECYCLE_EXECUTION_MARKER=replace:execution-marker-value") != 1 {
		t.Fatalf("launch child environment = %s", launch)
	}
}

func TestAHookCannotOverrideTheHarnessPasswordOrTheBrokerToken(t *testing.T) {
	fixture := lifecycleFailureFixture(t, map[string]string{
		lifecycle.EnvironmentScript: "export KLIP_OPENCODE_PASSWORD=packet-password\nexport KLIP_HARTEBEEST_TOKEN=packet-token\n",
	})
	options := fixture.options(fixture.planning)
	options.Password = "synthetic-harness-password"
	options.Env = append(options.Env, "HARTEBEEST_FAKE_DIGEST_VARIABLE=KLIP_OPENCODE_PASSWORD")
	outcome, err := Run(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	ready := mustRead(t, filepath.Join(filepath.Dir(fixture.planning), "steps", "implemented-1", "ready.json"))
	sum := sha256.Sum256([]byte(options.Password))
	if !strings.Contains(string(ready), hex.EncodeToString(sum[:])) || strings.Contains(string(ready), "packet-password") {
		t.Fatalf("harness password did not win: %s", ready)
	}
	rows := lifecycleRows(lifecycleJournal(t, outcome), "lifecycle.environment")
	if len(rows) == 0 {
		t.Fatal("no environment row")
	}
	for _, name := range []string{"KLIP_OPENCODE_PASSWORD", "KLIP_HARTEBEEST_TOKEN"} {
		if !containsString(rows[0].Lifecycle.Delta.Refused, name) {
			t.Errorf("%s was not refused: %+v", name, rows[0].Lifecycle.Delta.Refused)
		}
	}
}

func TestAnOperatorEnvironmentEntryWinsOverTheHookDelta(t *testing.T) {
	fixture := lifecycleFailureFixture(t, map[string]string{
		lifecycle.EnvironmentScript: "export PATH=/packet/path:/usr/bin:/bin\n",
	})
	options := fixture.options(fixture.planning)
	const operatorPath = "/usr/bin:/bin"
	options.Env = append(options.Env, "PATH="+operatorPath, "HARTEBEEST_FAKE_DIGEST_VARIABLE=PATH")
	outcome, err := Run(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	ready := string(mustRead(t, filepath.Join(filepath.Dir(fixture.planning), "steps", "implemented-1", "ready.json")))
	sum := sha256.Sum256([]byte(operatorPath))
	if !strings.Contains(ready, hex.EncodeToString(sum[:])) {
		t.Fatalf("operator PATH did not win: %s", ready)
	}
	rows := lifecycleRows(lifecycleJournal(t, outcome), "lifecycle.environment")
	if len(rows) == 0 || !containsString(rows[0].Lifecycle.Delta.Refused, "PATH") {
		t.Fatalf("PATH refusal missing: %+v", rows)
	}
}

func containsString(values []string, name string) bool {
	for _, value := range values {
		if value == name {
			return true
		}
	}
	return false
}

func TestAbsentHooksAreANoOp(t *testing.T) {
	fixture := newFixture(t, successfulLifecycleReplies())
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range lifecycleJournal(t, outcome) {
		if strings.HasPrefix(entry.Outcome, "lifecycle.") {
			t.Fatalf("absent hooks journaled %+v", entry)
		}
	}
	t.Run("live control", func(t *testing.T) {
		control := lifecycleFailureFixture(t, map[string]string{
			lifecycle.EnvironmentScript: "export LIVE_CONTROL=yes\n",
			lifecycle.InitScript:        "printf ran > \"$FAKE_RUN_DIR/live-control-marker\"\n",
		})
		outcome, err := Run(context.Background(), control.options(control.planning))
		if err != nil {
			t.Fatal(err)
		}
		if len(lifecycleRows(lifecycleJournal(t, outcome), "lifecycle.environment")) == 0 || len(lifecycleRows(lifecycleJournal(t, outcome), "lifecycle.init")) == 0 {
			t.Fatal("live control has no lifecycle rows")
		}
		if _, err := os.Stat(lifecycleMarker(filepath.Dir(control.config), "live-control-marker")); err != nil {
			t.Fatal(err)
		}
	})
}

func TestHartebeestsOwnEnvironmentIsUnchanged(t *testing.T) {
	t.Setenv("LIFECYCLE_PARENT_UNSET", "parent-value")
	before := os.Environ()
	fixture := lifecycleFailureFixture(t, map[string]string{
		lifecycle.EnvironmentScript: "export LIFECYCLE_PARENT_ADDED=child-value\nexport LIFECYCLE_PARENT_UNSET=changed\nunset LIFECYCLE_PARENT_UNSET\n",
	})
	_, err := Run(context.Background(), fixture.options(fixture.planning))
	if err != nil {
		t.Fatal(err)
	}
	if after := os.Environ(); !reflect.DeepEqual(before, after) {
		t.Fatalf("Hartebeest environment changed\nbefore=%v\nafter=%v", before, after)
	}
}

func TestABaseEnvironmentSecretIsNeverJournaled(t *testing.T) {
	for _, script := range []string{lifecycle.InitScript, lifecycle.DeinitScript} {
		t.Run(script, func(t *testing.T) {
			const secret = "synthetic-base-only-secret-40ef4d12"
			t.Setenv("LIFECYCLE_BASE_ONLY_SECRET", secret)
			bodies := map[string]string{lifecycle.InitScript: "exit 0\n"}
			bodies[script] = "printf '%s' \"$LIFECYCLE_BASE_ONLY_SECRET\"; printf '%s' \"$LIFECYCLE_BASE_ONLY_SECRET\" >&2\n"
			fixture := lifecycleFailureFixture(t, bodies)
			outcome, err := Run(context.Background(), fixture.options(fixture.planning))
			if err != nil {
				t.Fatal(err)
			}
			journal := string(mustRead(t, outcome.JournalPath))
			if strings.Contains(journal, secret) {
				t.Fatal("journal contains base secret")
			}
			if err := filepath.Walk(outcome.RunDir, func(path string, info os.FileInfo, err error) error {
				if err != nil || info.IsDir() {
					return err
				}
				data, readErr := os.ReadFile(path)
				if readErr != nil {
					return readErr
				}
				if strings.Contains(string(data), secret) {
					return fmt.Errorf("%s contains base secret", path)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			outcomeName := "lifecycle.init"
			if script == lifecycle.DeinitScript {
				outcomeName = "lifecycle.deinit"
			}
			rows := lifecycleRows(lifecycleJournal(t, outcome), outcomeName)
			if len(rows) != 1 || rows[0].Lifecycle.Stdout.SHA256 == "" || rows[0].Lifecycle.Stdout.Bytes != int64(len(secret)) {
				t.Fatalf("stream record = %+v", rows)
			}
		})
	}
}

func TestSpecialAgentsRunNoHooks(t *testing.T) {
	t.Run("ordinary control", func(t *testing.T) {
		fixture := lifecycleFailureFixture(t, map[string]string{lifecycle.InitScript: "printf ran > \"$FAKE_RUN_DIR/special-control\"\n"})
		if _, err := Run(context.Background(), fixture.options(fixture.planning)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(lifecycleMarker(filepath.Dir(fixture.config), "special-control")); err != nil {
			t.Fatal(err)
		}
	})
	for _, special := range []string{"route-planner", "transition-validator", "arbiter", "supervisor"} {
		t.Run(special, func(t *testing.T) {
			fixture := newFixtureWithPrepare(t, successfulLifecycleReplies(), "", "", func(t *testing.T, root, configPath string) {
				agent := "implementer"
				if special == "route-planner" {
					agent = "route-planner"
				}
				addLifecyclePacket(t, root, agent, map[string]string{lifecycle.InitScript: "printf ran > \"$FAKE_RUN_DIR/special-ran\"\n"})
				var document map[string]any
				if err := json.Unmarshal(mustRead(t, configPath), &document); err != nil {
					t.Fatal(err)
				}
				if special != "route-planner" {
					document["special-agents"].(map[string]any)[special] = map[string]any{"agent": agent}
				}
				encoded, err := json.MarshalIndent(document, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(configPath, append(encoded, '\n'), 0o600); err != nil {
					t.Fatal(err)
				}
			})
			outcome, err := Run(context.Background(), fixture.options(fixture.planning))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(lifecycleMarker(filepath.Dir(fixture.config), "special-ran")); !os.IsNotExist(err) {
				t.Fatalf("special agent ran hooks: %v", err)
			}
			if len(lifecycleRows(lifecycleJournal(t, outcome), "lifecycle.init")) != 0 {
				t.Fatal("special agent journaled init")
			}
		})
	}
}

func TestDeinitRunsOnFailureTimeoutAndCancel(t *testing.T) {
	t.Run("normal completion", func(t *testing.T) {
		fixture := lifecycleFailureFixture(t, map[string]string{lifecycle.InitScript: "exit 0\n", lifecycle.DeinitScript: "printf done > \"$FAKE_RUN_DIR/deinit-normal\"\n"})
		outcome, err := Run(context.Background(), fixture.options(fixture.planning))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(lifecycleMarker(filepath.Dir(fixture.config), "deinit-normal")); err != nil {
			t.Fatal(err)
		}
		entries := lifecycleJournal(t, outcome)
		deinit, completed := -1, -1
		for i, entry := range entries {
			if entry.StepID == "implemented-1" && entry.Outcome == "lifecycle.deinit" {
				deinit = i
			}
			if entry.StepID == "implemented-1" && entry.Outcome == "completed" {
				completed = i
			}
		}
		if deinit < 0 || deinit > completed {
			t.Fatalf("deinit %d completed %d", deinit, completed)
		}
	})
	t.Run("agent failure", func(t *testing.T) {
		replies := successfulLifecycleReplies()
		replies[1] = `{"version":1,"step":"implemented-1","evidence":[]}`
		fixture := lifecycleFixture(t, replies, "implementer", map[string]string{lifecycle.InitScript: "exit 0\n", lifecycle.DeinitScript: "printf done > \"$FAKE_RUN_DIR/deinit-failure\"\n"})
		outcome, err := Run(context.Background(), fixture.options(fixture.planning))
		if err == nil || outcome.Stopped != "implemented-1" {
			t.Fatalf("Run = %+v, %v", outcome, err)
		}
		if _, err := os.Stat(lifecycleMarker(filepath.Dir(fixture.config), "deinit-failure")); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("step timeout", func(t *testing.T) {
		fixture := lifecycleFixture(t, successfulLifecycleReplies(), "implementer", map[string]string{lifecycle.InitScript: "exit 0\n", lifecycle.DeinitScript: "printf done > \"$FAKE_RUN_DIR/deinit-timeout\"\n"})
		blockImplementedAgent(t, fixture)
		options := fixture.options(fixture.planning)
		options.MaxDuration = 50 * time.Millisecond
		outcome, err := Run(context.Background(), options)
		if err == nil || outcome.Stopped != "implemented-1" {
			t.Fatalf("timed out Run = %+v, %v", outcome, err)
		}
		if _, err := os.Stat(lifecycleMarker(filepath.Dir(fixture.config), "deinit-timeout")); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("cancel during agent wait", func(t *testing.T) {
		fixture := lifecycleFixture(t, successfulLifecycleReplies(), "implementer", map[string]string{lifecycle.InitScript: "exit 0\n", lifecycle.DeinitScript: "printf done > \"$FAKE_RUN_DIR/deinit-agent-cancel\"\n"})
		blockImplementedAgent(t, fixture)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { _, err := Run(ctx, fixture.options(fixture.planning)); done <- err }()
		readyPattern := filepath.Join(filepath.Dir(fixture.planning), "steps", "implemented-*", "ready.json")
		deadline := time.Now().Add(5 * time.Second)
		for {
			matches, _ := filepath.Glob(readyPattern)
			if len(matches) > 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("agent never launched")
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("cancelled run succeeded")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("cancelled run did not return")
		}
		if _, err := os.Stat(lifecycleMarker(filepath.Dir(fixture.config), "deinit-agent-cancel")); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("cancel during init", func(t *testing.T) {
		fixture := lifecycleFailureFixture(t, map[string]string{lifecycle.InitScript: "sleep 30\n", lifecycle.DeinitScript: "printf done > \"$FAKE_RUN_DIR/deinit-init-cancel\"\n"})
		ctx, cancel := context.WithCancel(context.Background())
		go func() { time.Sleep(100 * time.Millisecond); cancel() }()
		options := fixture.options(fixture.planning)
		options.LifecycleTimeouts.Init = 30 * time.Second
		options.LifecycleTimeouts.Grace = 10 * time.Millisecond
		outcome, err := Run(ctx, options)
		if err == nil {
			t.Fatal("cancelled run succeeded")
		}
		rows := lifecycleRows(lifecycleJournal(t, outcome), "lifecycle.init")
		if len(rows) != 1 || !rows[0].Lifecycle.Canceled {
			t.Fatalf("init rows = %+v", rows)
		}
		if _, err := os.Stat(lifecycleMarker(filepath.Dir(fixture.config), "deinit-init-cancel")); err != nil {
			t.Fatal(err)
		}
	})
}

func TestADeinitOnlyRoleRunsAfterShutdown(t *testing.T) {
	bodies := map[string]string{lifecycle.DeinitScript: "printf done > \"$FAKE_RUN_DIR/deinit-only-ran\"\n"}
	t.Run("normal completion", func(t *testing.T) {
		fixture := lifecycleFailureFixture(t, bodies)
		outcome, err := Run(context.Background(), fixture.options(fixture.planning))
		if err != nil {
			t.Fatal(err)
		}
		requireDeinitOnlyCleanup(t, fixture, outcome)
	})
	t.Run("agent failure", func(t *testing.T) {
		replies := successfulLifecycleReplies()
		replies[1] = `{"version":1,"step":"implemented-1","evidence":[]}`
		fixture := lifecycleFixture(t, replies, "implementer", bodies)
		outcome, err := Run(context.Background(), fixture.options(fixture.planning))
		if err == nil {
			t.Fatal("agent failure completed")
		}
		requireDeinitOnlyCleanup(t, fixture, outcome)
	})
	t.Run("step timeout", func(t *testing.T) {
		fixture := lifecycleFixture(t, successfulLifecycleReplies(), "implementer", bodies)
		blockImplementedAgent(t, fixture)
		options := fixture.options(fixture.planning)
		options.MaxDuration = 50 * time.Millisecond
		outcome, err := Run(context.Background(), options)
		if err == nil {
			t.Fatal("step timeout completed")
		}
		requireDeinitOnlyCleanup(t, fixture, outcome)
	})
	t.Run("cancel during agent wait", func(t *testing.T) {
		fixture := lifecycleFixture(t, successfulLifecycleReplies(), "implementer", bodies)
		blockImplementedAgent(t, fixture)
		ctx, cancel := context.WithCancel(context.Background())
		type runResult struct {
			outcome *Outcome
			err     error
		}
		done := make(chan runResult, 1)
		go func() {
			outcome, err := Run(ctx, fixture.options(fixture.planning))
			done <- runResult{outcome: outcome, err: err}
		}()
		readyPattern := filepath.Join(filepath.Dir(fixture.planning), "steps", "implemented-*", "ready.json")
		deadline := time.Now().Add(5 * time.Second)
		for {
			matches, _ := filepath.Glob(readyPattern)
			if len(matches) > 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("agent never launched")
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
		select {
		case result := <-done:
			if result.err == nil {
				t.Fatal("cancelled run succeeded")
			}
			requireDeinitOnlyCleanup(t, fixture, result.outcome)
		case <-time.After(10 * time.Second):
			t.Fatal("cancelled run did not return")
		}
	})
}

func requireDeinitOnlyCleanup(t *testing.T, fixture *runFixture, outcome *Outcome) {
	t.Helper()
	if _, err := os.Stat(lifecycleMarker(filepath.Dir(fixture.config), "deinit-only-ran")); err != nil {
		t.Errorf("de-init-only marker: %v", err)
	}
	rows := lifecycleRows(lifecycleJournal(t, outcome), "lifecycle.deinit")
	if len(rows) != 1 || rows[0].Lifecycle.Script != lifecycle.DeinitScript {
		t.Errorf("de-init-only rows = %+v", rows)
	}
}

func blockImplementedAgent(t *testing.T, fixture *runFixture) {
	t.Helper()
	fixture.server.Close()
	block := make(chan struct{})
	var calls atomic.Int64
	fixture.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 1 {
			<-block
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data":   []any{map[string]any{"id": "msg_1", "type": "assistant", "text": successfulLifecycleReplies()[0], "finish": "stop", "time": map[string]any{"completed": 1.0}}},
			"cursor": map[string]any{"next": nil},
		})
	}))
	t.Cleanup(func() { close(block); fixture.server.Close() })
}
