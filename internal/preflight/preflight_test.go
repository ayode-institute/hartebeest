// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package preflight

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type preflightTestFixture struct {
	root    string
	options Options
}

func newPreflightTestFixture(t *testing.T) *preflightTestFixture {
	t.Helper()
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "agents.json"), []byte("{}\n"), 0o600)
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "agents.json"},
		{"-c", "user.email=fixture@example.invalid", "-c", "user.name=Fixture", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture"},
	} {
		runTestGit(t, root, args...)
	}
	unsetPreflightTestVariable(t, "PUKU_HOME")
	return &preflightTestFixture{root: root, options: Options{
		Worktree: root, ConfigPath: "agents.json", StateRoot: t.TempDir(), IssueRef: "owner/project#120",
		RunID: "run-1", RunDir: t.TempDir(), PukuBin: buildTestFakePuku(t),
		Timeouts: Timeouts{Environment: 2 * time.Second, Init: 2 * time.Second, Deinit: 2 * time.Second, Prepare: 10 * time.Second, MCP: 2 * time.Second, Lock: time.Second, Grace: 20 * time.Millisecond},
	}}
}

func buildTestFakePuku(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "puku")
	command := exec.Command("go", "build", "-o", path, "./internal/preflight/testdata/fakepuku")
	command.Dir = "../.."
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build fake puku: %v: %s", err, output)
	}
	return path
}

func unsetPreflightTestVariable(t *testing.T, name string) {
	t.Helper()
	value, present := os.LookupEnv(name)
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if present {
			_ = os.Setenv(name, value)
		} else {
			_ = os.Unsetenv(name)
		}
	})
}

func runTestGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = root
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func writeTestFile(t *testing.T, path string, body []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, mode); err != nil {
		t.Fatal(err)
	}
}

func writeTestScript(t *testing.T, root, name, body string) {
	t.Helper()
	mode := os.FileMode(0o700)
	if name == "environment.sh" {
		mode = 0o600
	}
	writeTestFile(t, filepath.Join(root, name), []byte(body), mode)
}

func prepareTestFixture(t *testing.T, fixture *preflightTestFixture) *Preparation {
	t.Helper()
	preparation, err := Prepare(context.Background(), fixture.options)
	if err != nil {
		t.Fatalf("Prepare: %v; record = %+v", err, preparation)
	}
	if preparation == nil || len(preparation.Bytes) == 0 || preparation.Record.Failure != nil {
		t.Fatalf("Prepare returned an incomplete record: %+v", preparation)
	}
	return preparation
}

func requirePreflightRule(t *testing.T, err error, rule string) {
	t.Helper()
	if !errors.Is(err, ErrPreflight) || RefusalRule(err) != rule {
		t.Fatalf("error = %v (rule %q); want %s", err, RefusalRule(err), rule)
	}
}

func frozenSummaryForTest(preparation *Preparation) Summary {
	summary := preparation.Summary
	summary.RecordPath = "preparation.json"
	return summary
}

func commandCount(record Record, name string) int {
	count := 0
	for _, command := range record.Commands {
		if command.Name == name {
			count++
		}
	}
	return count
}

func attemptCount(t *testing.T, root string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "preparations.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Count(data, []byte{'\n'})
}

func testDigest(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func TestScriptValidationRefusals(t *testing.T) {
	tests := map[string]func(*testing.T, string){
		"symlink": func(t *testing.T, root string) {
			writeTestScript(t, root, "real-environment.sh", ":\n")
			if err := os.Symlink(filepath.Join(root, "real-environment.sh"), filepath.Join(root, "environment.sh")); err != nil {
				t.Fatal(err)
			}
		},
		"directory": func(t *testing.T, root string) {
			if err := os.Mkdir(filepath.Join(root, "init.sh"), 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"init not executable": func(t *testing.T, root string) {
			writeTestFile(t, filepath.Join(root, "init.sh"), []byte(":\n"), 0o600)
		},
		"invalid syntax": func(t *testing.T, root string) {
			writeTestScript(t, root, "de-init.sh", "if then\n")
		},
	}
	for name, setup := range tests {
		t.Run(name, func(t *testing.T) {
			fixture := newPreflightTestFixture(t)
			setup(t, fixture.root)
			_, err := Prepare(context.Background(), fixture.options)
			requirePreflightRule(t, err, "P1")
		})
	}
}

func TestEnvironmentFailureStopsPreparation(t *testing.T) {
	t.Run("exit", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		writeTestScript(t, fixture.root, "environment.sh", "exit 7\n")
		_, err := Prepare(context.Background(), fixture.options)
		requirePreflightRule(t, err, "P2")
	})
	t.Run("timeout", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		fixture.options.Timeouts.Environment = 40 * time.Millisecond
		writeTestScript(t, fixture.root, "environment.sh", "while :; do sleep 1; done\n")
		_, err := Prepare(context.Background(), fixture.options)
		requirePreflightRule(t, err, "P2")
	})
}

func TestChangedTopLevelScriptRefusesTheRun(t *testing.T) {
	for _, name := range []string{"environment.sh", "init.sh", "de-init.sh"} {
		t.Run(name, func(t *testing.T) {
			fixture := newPreflightTestFixture(t)
			writeTestScript(t, fixture.root, name, ":\n")
			preparation := prepareTestFixture(t, fixture)
			writeTestScript(t, fixture.root, name, ": # changed\n")
			if name == "de-init.sh" {
				_, err := Teardown(context.Background(), frozenSummaryForTest(preparation), preparation.Bytes, fixture.options.RunDir, fixture.options)
				requirePreflightRule(t, err, "P2")
				return
			}
			_, err := Verify(context.Background(), frozenSummaryForTest(preparation), preparation.Bytes, fixture.options)
			requirePreflightRule(t, err, "P2")
		})
	}
}

func TestLockTimeoutRefuses(t *testing.T) {
	fixture := newPreflightTestFixture(t)
	layout, err := resolveLayout(fixture.options)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := acquireLock(context.Background(), layout.lockPath, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	fixture.options.Timeouts.Lock = 30 * time.Millisecond
	_, err = Prepare(context.Background(), fixture.options)
	requirePreflightRule(t, err, "P6")
}

func TestInitFailureRefuses(t *testing.T) {
	fixture := newPreflightTestFixture(t)
	const secret = "init-output-must-not-be-recorded"
	writeTestScript(t, fixture.root, "init.sh", "printf '%s\n' '"+secret+"'; exit 7\n")
	preparation, err := Prepare(context.Background(), fixture.options)
	requirePreflightRule(t, err, "P9")
	if preparation == nil || preparation.Record.Failure == nil || preparation.Record.Failure.Kind != "preparation" || preparation.Record.Failure.Rule != "P9" {
		t.Fatalf("failure record = %+v", preparation)
	}
	if bytes.Contains(preparation.Bytes, []byte(secret)) {
		t.Fatal("the preparation record retained init output text")
	}
	if commandCount(preparation.Record, "init") != 1 {
		t.Fatalf("init commands = %+v", preparation.Record.Commands)
	}
}

func TestInitTimeoutKillsTheProcessGroup(t *testing.T) {
	fixture := newPreflightTestFixture(t)
	fixture.options.Timeouts.Init = 50 * time.Millisecond
	writeTestScript(t, fixture.root, "init.sh", "bash -c 'trap \"\" TERM; while :; do sleep 1; done' &\nchild=$!\nprintf '%s\\n' \"$child\" > \"$PWD/init-child.pid\"\ntrap \"\" TERM\nwhile :; do sleep 1; done\n")
	preparation, err := Prepare(context.Background(), fixture.options)
	requirePreflightRule(t, err, "P9")
	if preparation == nil || commandCount(preparation.Record, "init") != 1 {
		t.Fatalf("init record = %+v", preparation)
	}
	command := preparation.Record.Commands[0]
	if !command.TimedOut {
		t.Fatalf("init command was not marked timed out: %+v", command)
	}
	data, readErr := os.ReadFile(filepath.Join(fixture.root, "init-child.pid"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	var pid int
	if _, err := fmt.Sscanf(string(data), "%d", &pid); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Fatalf("init child process %d survives process-group kill: %v", pid, err)
	}
}

func TestRepeatedPreparationIsIdempotent(t *testing.T) {
	fixture := newPreflightTestFixture(t)
	first := prepareTestFixture(t, fixture)
	if !first.Record.Puku.Built || commandCount(first.Record, "index build") != 1 {
		t.Fatalf("first preparation did not build once: %+v", first.Record.Puku)
	}
	writeTestFile(t, first.Record.Puku.IndexPath, []byte("stale\n"), 0o600)
	fixture.options.RunID = "run-2"
	second := prepareTestFixture(t, fixture)
	if !second.Record.Puku.Refreshed || commandCount(second.Record, "index refresh") != 1 || commandCount(second.Record, "index build") != 0 {
		t.Fatalf("second preparation did not refresh once: %+v commands=%+v", second.Record.Puku, second.Record.Commands)
	}
	if first.Record.Attempt != 1 || second.Record.Attempt != 2 || attemptCount(t, first.Record.Preparation.Root) != 2 {
		t.Fatalf("attempt records = %d, %d; log has %d", first.Record.Attempt, second.Record.Attempt, attemptCount(t, first.Record.Preparation.Root))
	}
	events, err := os.ReadFile(first.Record.Events.Path)
	if err != nil {
		t.Fatal(err)
	}
	if got := bytes.Count(events, []byte(" PREPARED ")); got != 2 {
		t.Fatalf("PREPARED events = %d, want 2:\n%s", got, events)
	}
	lock, err := acquireLock(context.Background(), first.Record.Preparation.LockPath, 100*time.Millisecond)
	if err != nil {
		t.Fatalf("preparation left a stale lock: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRecordWriteRefusal(t *testing.T) {
	fixture := newPreflightTestFixture(t)
	layout, err := resolveLayout(fixture.options)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(layout.root, "preparations.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err = Prepare(context.Background(), fixture.options)
	requirePreflightRule(t, err, "P10")
}
