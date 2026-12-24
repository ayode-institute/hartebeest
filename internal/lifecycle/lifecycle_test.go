// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type testDigests map[string]string

func (d testDigests) Digest(name string) (string, bool) {
	value, ok := d[name]
	return value, ok
}

func testScript(t *testing.T, name, body string) Script {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	digest, err := fileDigest(path)
	if err != nil {
		t.Fatal(err)
	}
	return Script{Name: name, Path: path, SHA256: digest}
}

func valueNamed(values []Value, name string) (Value, bool) {
	for _, value := range values {
		if value.Name == name {
			return value, true
		}
	}
	return Value{}, false
}

func TestSourcingPreparesTheExportedDelta(t *testing.T) {
	t.Setenv("LIFECYCLE_CHANGED", "before-value")
	t.Setenv("LIFECYCLE_UNSET", "unset-value")
	t.Setenv("LIFECYCLE_HARNESS", "operator-value")
	t.Setenv("KLIP_LIFECYCLE_RESERVED", "reserved-before")
	work := t.TempDir()
	instance := t.TempDir()
	prepare := `export ROOT_DIRECTORY="$PWD"
export FUNCTION_LIBRARY_PATHNAME="$PWD/functions.sh"
export COMMON_BASH_HEADER_CODE_PATHNAME="$PWD/header.sh"
export PATH="$PWD/repository-bin:$PATH"
export GOCACHE="$PWD/go-cache"
`
	if err := os.WriteFile(filepath.Join(work, "prepare-environment.sh"), []byte(prepare), 0o600); err != nil {
		t.Fatal(err)
	}
	script := testScript(t, EnvironmentScript, `. ./prepare-environment.sh
export LIFECYCLE_ADDED='added-value'
export LIFECYCLE_CHANGED='after-value'
export LIFECYCLE_HARNESS='packet-value'
export KLIP_LIFECYCLE_RESERVED='reserved-after'
unset LIFECYCLE_UNSET
`)
	result, delta := Source(context.Background(), script, work, instance,
		[]string{"LIFECYCLE_HARNESS"}, Timeouts{Environment: 5 * time.Second, Grace: 20 * time.Millisecond})
	if result.Err != nil {
		t.Fatalf("Source: %+v", result)
	}
	for _, test := range []struct {
		name  string
		value string
	}{
		{"ROOT_DIRECTORY", work},
		{"FUNCTION_LIBRARY_PATHNAME", filepath.Join(work, "functions.sh")},
		{"COMMON_BASH_HEADER_CODE_PATHNAME", filepath.Join(work, "header.sh")},
		{"GOCACHE", filepath.Join(work, "go-cache")},
	} {
		if !strings.Contains(strings.Join(delta.Overrides(), "\n"), test.name+"="+test.value) {
			t.Errorf("override for %s missing: %v", test.name, delta.Overrides())
		}
	}
	overrides := strings.Join(delta.Overrides(), "\n")
	for _, want := range []string{
		"LIFECYCLE_ADDED=added-value",
		"LIFECYCLE_CHANGED=after-value",
		"PATH=" + filepath.Join(work, "repository-bin") + ":",
	} {
		if !strings.Contains(overrides, want) {
			t.Errorf("overrides %q do not contain %q", overrides, want)
		}
	}
	if strings.Contains(overrides, "packet-value") || strings.Contains(overrides, "reserved-after") {
		t.Fatalf("harness or reserved value was not refused: %v", delta)
	}
	if got := delta.UnsetNames(); len(got) != 1 || got[0] != "LIFECYCLE_UNSET" {
		t.Fatalf("unset = %v", got)
	}
	if got := delta.ScriptEnvironment([]string{"LIFECYCLE_UNSET=base", "KEEP=yes"}); strings.Contains(strings.Join(got, "\n"), "LIFECYCLE_UNSET=") || !strings.Contains(strings.Join(got, "\n"), "LIFECYCLE_ADDED=added-value") {
		t.Fatalf("script environment = %v", got)
	}
	child := delta.ChildEnvironment([]string{"OPERATOR=replace:kept"})
	for _, want := range []string{"LIFECYCLE_ADDED=replace:added-value", "LIFECYCLE_CHANGED=replace:after-value", "LIFECYCLE_UNSET=unset"} {
		if !strings.Contains(strings.Join(child, "\n"), want) {
			t.Errorf("child environment %v missing %q", child, want)
		}
	}
	for _, group := range [][]Value{delta.Added, delta.Changed, delta.Unset} {
		for _, value := range group {
			if value.Name == "LIFECYCLE_CHANGED" && value.BeforeSHA256 == "" {
				t.Error("changed value lacks its before digest")
			}
		}
	}
	encoded, err := json.Marshal(delta)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"added-value", "after-value", "before-value", "unset-value", "packet-value", "reserved-after"} {
		if strings.Contains(string(encoded), secret) {
			t.Errorf("journal record contains value %q: %s", secret, encoded)
		}
	}
	if len(delta.Refused) != 2 {
		t.Fatalf("refused = %v", delta.Refused)
	}
}

func TestExitOrExecInTheEnvironmentScriptIsAnEnvironmentFailure(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
	}{
		{"exit", "exit 0\n"},
		{"exec", "exec true\n"},
		{"set-e", "false\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			instance := t.TempDir()
			script := testScript(t, EnvironmentScript, test.body)
			result, delta := Source(context.Background(), script, t.TempDir(), instance, nil, Timeouts{Environment: 2 * time.Second, Grace: 20 * time.Millisecond})
			if result.Err == nil || !strings.Contains(result.Err.Error(), "sourced script ended the shell before the after-capture") {
				t.Fatalf("result = %+v", result)
			}
			if delta != nil {
				t.Fatalf("unexpected delta: %+v", delta)
			}
		})
	}
	t.Run("pre-created after", func(t *testing.T) {
		instance := t.TempDir()
		scratch := filepath.Join(instance, "lifecycle")
		if err := os.MkdirAll(scratch, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(scratch, "after.env"), []byte("STALE=yes\x00"), 0o600); err != nil {
			t.Fatal(err)
		}
		result, delta := Source(context.Background(), testScript(t, EnvironmentScript, "exit 0\n"), t.TempDir(), instance, nil, Timeouts{Environment: time.Second})
		if result.Err == nil || delta != nil {
			t.Fatalf("stale capture accepted: result=%+v delta=%+v", result, delta)
		}
	})
	t.Run("output is digest only", func(t *testing.T) {
		const secret = "synthetic-lifecycle-output-secret"
		script := testScript(t, EnvironmentScript, "printf '%s' '"+secret+"'; printf '%s' '"+secret+"' >&2; false\n")
		result, _ := Source(context.Background(), script, t.TempDir(), t.TempDir(), nil, Timeouts{Environment: time.Second})
		if result.Stdout.Bytes != int64(len(secret)) || result.Stderr.Bytes != int64(len(secret)) || result.Stdout.SHA256 == "" || result.Stderr.SHA256 == "" {
			t.Fatalf("stream records = %+v %+v", result.Stdout, result.Stderr)
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("record leaked output: %s", encoded)
		}
	})
}

func TestAStaleAfterCaptureIsNotReused(t *testing.T) {
	instance := t.TempDir()
	result, delta := Source(context.Background(), testScript(t, EnvironmentScript, "export FIRST=yes\n"), t.TempDir(), instance, nil, Timeouts{Environment: time.Second})
	if result.Err != nil || delta == nil {
		t.Fatalf("first source: %+v", result)
	}
	result, delta = Source(context.Background(), testScript(t, EnvironmentScript, "exit 0\n"), t.TempDir(), instance, nil, Timeouts{Environment: time.Second})
	if result.Err == nil || delta != nil {
		t.Fatalf("second source reused a capture: %+v %+v", result, delta)
	}
}

func TestTheCaptureDirectoryIsRemovedAfterTheDelta(t *testing.T) {
	for _, body := range []string{"export OK=yes\n", "exit 0\n"} {
		instance := t.TempDir()
		Source(context.Background(), testScript(t, EnvironmentScript, body), t.TempDir(), instance, nil, Timeouts{Environment: time.Second})
		if _, err := os.Stat(filepath.Join(instance, "lifecycle")); !os.IsNotExist(err) {
			t.Fatalf("capture directory remains after %q: %v", body, err)
		}
	}
}

func TestExecKeepsTheProcessGroupAndStreamDigests(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "child.pid")
	const secret = "synthetic-exec-output-secret"
	command := "printf '%s' '" + secret + "'; printf '%s' '" + secret + "' >&2; sleep 30 & echo $! > \"$LIFECYCLE_TEST_PID_PATH\"; wait"
	result := Exec(context.Background(), []string{"bash", "-c", command}, t.TempDir(), append(os.Environ(), "LIFECYCLE_TEST_PID_PATH="+pidPath), 100*time.Millisecond, 20*time.Millisecond)
	if !result.TimedOut || result.Canceled {
		t.Fatalf("result = %+v", result)
	}
	if result.Stdout.Bytes != int64(len(secret)) || result.Stderr.Bytes != int64(len(secret)) || result.Stdout.SHA256 == "" || result.Stderr.SHA256 == "" {
		t.Fatalf("stream records = %+v %+v", result.Stdout, result.Stderr)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), secret) {
		t.Fatalf("record leaked output: %s", encoded)
	}
	assertProcessGone(t, pidPath)
}

func TestAHookTimeoutKillsTheProcessGroup(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "child.pid")
	script := testScript(t, InitScript, "sleep 30 & echo $! > \"$LIFECYCLE_TEST_PID_PATH\"; wait\n")
	started := time.Now()
	result := Run(context.Background(), script, t.TempDir(), append(os.Environ(), "LIFECYCLE_TEST_PID_PATH="+pidPath), 100*time.Millisecond, 20*time.Millisecond)
	if !result.TimedOut || result.Canceled {
		t.Fatalf("result = %+v", result)
	}
	if time.Since(started) > 3*time.Second {
		t.Fatalf("timeout took %s", time.Since(started))
	}
	assertProcessGone(t, pidPath)
}

func TestACanceledHookKillsTheProcessGroup(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "child.pid")
	script := testScript(t, InitScript, "sleep 30 & echo $! > \"$LIFECYCLE_TEST_PID_PATH\"; wait\n")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Result, 1)
	go func() {
		done <- Run(ctx, script, t.TempDir(), append(os.Environ(), "LIFECYCLE_TEST_PID_PATH="+pidPath), 30*time.Second, 20*time.Millisecond)
	}()
	waitForFile(t, pidPath)
	started := time.Now()
	cancel()
	result := <-done
	if !result.Canceled || result.TimedOut {
		t.Fatalf("result = %+v", result)
	}
	if time.Since(started) > 2*time.Second {
		t.Fatalf("cancellation took %s", time.Since(started))
	}
	assertProcessGone(t, pidPath)
}

func TestAHookTimeoutKillsAChildThatOutlivesItsLeader(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "child.pid")
	script := testScript(t, InitScript, leaderExitsOnTermScript)
	result := Run(context.Background(), script, t.TempDir(), append(os.Environ(), "LIFECYCLE_TEST_PID_PATH="+pidPath), 250*time.Millisecond, 20*time.Millisecond)
	if !result.TimedOut || result.Canceled || result.Status != 0 {
		t.Fatalf("result = %+v", result)
	}
	assertProcessGone(t, pidPath)
}

func TestACanceledHookKillsAChildThatOutlivesItsLeader(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "child.pid")
	script := testScript(t, InitScript, leaderExitsOnTermScript)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Result, 1)
	go func() {
		done <- Run(ctx, script, t.TempDir(), append(os.Environ(), "LIFECYCLE_TEST_PID_PATH="+pidPath), 30*time.Second, 20*time.Millisecond)
	}()
	waitForFile(t, pidPath)
	cancel()
	result := <-done
	if !result.Canceled || result.TimedOut || result.Status != 0 {
		t.Fatalf("result = %+v", result)
	}
	assertProcessGone(t, pidPath)
}

const leaderExitsOnTermScript = `trap 'exit 0' TERM
bash -c 'trap "" TERM; printf "%s" "$$" > "$LIFECYCLE_TEST_PID_PATH"; exec sleep 30' </dev/null >/dev/null 2>&1 &
wait
`

func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("child did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func assertProcessGone(t *testing.T, pidPath string) {
	t.Helper()
	data, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Kill(pid, syscall.SIGKILL) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		err = syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("child process %d survives: %v", pid, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestDiscoverChecksManifestDigestAndRegularFiles(t *testing.T) {
	dir := t.TempDir()
	script := testScript(t, InitScript, "exit 0\n")
	data, err := os.ReadFile(script.Path)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, InitScript)
	if err := os.WriteFile(path, data, 0o700); err != nil {
		t.Fatal(err)
	}
	scripts, err := Discover(dir, testDigests{InitScript: script.SHA256})
	if err != nil || scripts[InitScript].SHA256 != script.SHA256 {
		t.Fatalf("Discover: %+v, %v", scripts, err)
	}
	if _, err := Discover(dir, testDigests{InitScript: strings.Repeat("0", 64)}); err == nil {
		t.Fatal("digest mismatch accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(script.Path, path); err != nil {
		t.Fatal(err)
	}
	if _, err := Discover(dir, testDigests{InitScript: script.SHA256}); err == nil {
		t.Fatal("symlink accepted")
	}
}
