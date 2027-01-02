// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/execution"
	"github.com/ayode-institute/hartebeest/internal/registry"
	"github.com/ayode-institute/hartebeest/internal/runtimeconfig"
)

// `make build` and install.sh stamp the Git tag into main.version with
// `-ldflags "-X main.version=…"`. A constant, or a renamed variable, cannot be
// stamped and would silently report the development string in a release.
func TestVersionDefaultIsStampable(t *testing.T) {
	if version != "0.1.0-dev" {
		t.Fatalf("unstamped default changed: %q (build paths stamp main.version)", version)
	}
}

func TestProjectionCommandWritesTheSiblingSafeView(t *testing.T) {
	var stdout, stderr strings.Builder
	if err := run([]string{"projection", "--config", "../../examples/agents.json"}, &stdout, &stderr); err != nil {
		t.Fatalf("projection: %v", err)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(stdout.String()), &document); err != nil {
		t.Fatal(err)
	}
	if len(document) != 2 || document["providers"] == nil || document["agents"] == nil {
		t.Fatalf("projection carries %v", document)
	}
}

// A machine's `requires` names a probe, and a probe this binary does not
// implement is a precondition nothing can decide. The registry is published so
// a repository guard can refuse such a machine before a run starts.
func TestMachineChecksListsTheProbeRegistry(t *testing.T) {
	var stdout, stderr strings.Builder
	if err := run([]string{"machine", "checks"}, &stdout, &stderr); err != nil {
		t.Fatalf("machine checks: %v", err)
	}
	for _, want := range []string{"checkout-present", "checkout-clean", "plan-approved"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("registry does not name %q:\n%s", want, stdout.String())
		}
	}
}

func TestVersionCommand(t *testing.T) {
	var stdout, stderr strings.Builder
	if err := run([]string{"version"}, &stdout, &stderr); err != nil {
		t.Fatalf("version: %v", err)
	}
	if got, want := stdout.String(), "hartebeest "+version+"\n"; got != want {
		t.Fatalf("version stdout = %q, want %q", got, want)
	}
	if stderr.String() != "" {
		t.Fatalf("version stderr = %q, want empty", stderr.String())
	}
}

// A resume launches the plan's programs, and an explicit flag still wins: an
// operator resuming against a replacement runtime must be able to say so, and a
// flag left out must not silently fall back to the PATH.
func TestResumeUsesThePlansRecordedPrograms(t *testing.T) {
	recorded := execution.LaunchRecord{
		OpenCode: "/usr/local/bin/opencode", Blesbok: "/opt/blesbok",
		ProviderID: "modelrouter", Report: "/state/report.json",
	}
	flags := launchSelection{openCode: "opencode", blesbok: "blesbok", provider: "blesbok", report: ""}

	got := withRecorded(flags, map[string]bool{}, recorded)
	if got.openCode != recorded.OpenCode || got.blesbok != recorded.Blesbok ||
		got.provider != recorded.ProviderID || got.report != recorded.Report {
		t.Fatalf("a resume ignored the plan's record: %+v", got)
	}

	given := withRecorded(flags, map[string]bool{"opencode": true, "blesbok": true, "provider-id": true}, recorded)
	if given.openCode != "opencode" || given.blesbok != "blesbok" || given.provider != "blesbok" {
		t.Fatalf("an explicit flag was overridden by the record: %+v", given)
	}
	if given.report != recorded.Report {
		t.Fatalf("a flag left out lost the plan's record: %+v", given)
	}
}

// The programs a launch hands to Klipspringer belong to Hartebeest's host
// policy, not to whichever process started Hartebeest. An explicit flag still
// wins, and an absent policy entry leaves the built-in name.
func TestLaunchDefaultsComeFromTheRuntimePolicy(t *testing.T) {
	binaries := runtimeconfig.Binaries{Blesbok: "/opt/blesbok", Opencode: "/opt/opencode"}
	flags := launchSelection{openCode: "opencode", blesbok: "blesbok"}

	fromPolicy := launchDefaults(flags, map[string]bool{}, binaries)
	if fromPolicy.blesbok != binaries.Blesbok || fromPolicy.openCode != binaries.Opencode {
		t.Fatalf("the runtime policy was ignored: %+v", fromPolicy)
	}

	given := launchDefaults(flags, map[string]bool{"blesbok": true, "opencode": true}, binaries)
	if given.blesbok != "blesbok" || given.openCode != "opencode" {
		t.Fatalf("an explicit flag was overridden by the policy: %+v", given)
	}

	bare := launchDefaults(flags, map[string]bool{}, runtimeconfig.Binaries{})
	if bare.blesbok != "blesbok" || bare.openCode != "opencode" {
		t.Fatalf("an empty policy changed the built-in names: %+v", bare)
	}
}

// A resume still runs the plan's recorded programs even when the host policy
// names different ones: the plan was validated against that runtime.
func TestRecordedProgramsOutrankTheRuntimePolicy(t *testing.T) {
	recorded := execution.LaunchRecord{OpenCode: "/plan/opencode", Blesbok: "/plan/blesbok"}
	selection := launchDefaults(launchSelection{openCode: "opencode", blesbok: "blesbok"},
		map[string]bool{}, runtimeconfig.Binaries{Blesbok: "/host/blesbok", Opencode: "/host/opencode"})
	got := withRecorded(selection, map[string]bool{}, recorded)
	if got.openCode != recorded.OpenCode || got.blesbok != recorded.Blesbok {
		t.Fatalf("the runtime policy displaced the plan's record: %+v", got)
	}
}

// The fleet's storage root is absolute by contract; a relative one would land
// the issue tree wherever the process happened to stand.
func TestStorageRootMustBeAbsolute(t *testing.T) {
	var stdout, stderr strings.Builder
	base := []string{
		"--config", "/config.json", "--machine", "/machine.json", "--cwd", "/tmp",
		"--state-root", "/state", "--sassaby-root", "/mount", "--planning-issue", "owner/project#1",
		"--prompt", "Resolve the issue", "--storage-root", "relative/eland",
	}
	if err := run(append([]string{"plan"}, base...), &stdout, &stderr); err == nil {
		t.Fatal("plan accepted a relative storage root")
	}
	if err := run([]string{"status", "--run", "/run", "--storage-root", "relative/eland"}, &stdout, &stderr); err == nil {
		t.Fatal("status accepted a relative storage root")
	}
	if err := run([]string{"run", "--route", "/run/route.accepted.json", "--accept", "evidence", "--storage-root", "relative/eland"}, &stdout, &stderr); err == nil {
		t.Fatal("run accepted a relative storage root")
	}
}

// Planning has no address of its own, so the operator must name the issue whose
// leaf receives the planner's logs. The leaf is computed by the registry's one
// address function and created before any launch.
func TestResolvePlanningLeaf(t *testing.T) {
	root := t.TempDir()
	leaf, ref, err := resolvePlanningLeaf(root, "owner/project#7")
	if err != nil {
		t.Fatalf("a planning issue was refused: %v", err)
	}
	if ref != "owner/project#7" {
		t.Fatalf("planning ref = %q", ref)
	}
	want, err := registry.Leaf(root, "project", 7)
	if err != nil {
		t.Fatal(err)
	}
	if leaf != want {
		t.Fatalf("leaf = %q, want %q", leaf, want)
	}
	if info, err := os.Stat(leaf); err != nil || !info.IsDir() {
		t.Fatalf("the planning leaf was not created: %v", err)
	}
	for _, raw := range []string{"", "project", "#7", "project#", "project#0", "project#abc", "project#7", "owner/project#100000000"} {
		if _, _, err := resolvePlanningLeaf(root, raw); err == nil {
			t.Fatalf("planning issue %q was accepted", raw)
		}
	}
}

// The run context treats both SIGINT and SIGTERM as a stop. Execution is entered
// under this context, so its deferred release runs before the process exits.
func TestRunContextStopsOnInterruptAndTerminate(t *testing.T) {
	for _, signal := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(signal.String(), func(t *testing.T) {
			ctx, stop := runContext()
			defer stop()
			if err := syscall.Kill(os.Getpid(), signal); err != nil {
				t.Fatalf("send %s: %v", signal, err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
				t.Fatalf("%s did not cancel the run context", signal)
			}
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("%s context error = %v, want canceled", signal, ctx.Err())
			}
		})
	}
}

func TestResolveKlipspringerUsesTheRuntimePolicy(t *testing.T) {
	binaries := runtimeconfig.Binaries{Klipspringer: "/opt/klipspringer"}
	if got := resolveKlipspringer("", false, binaries); got != "/opt/klipspringer" {
		t.Fatalf("policy path = %q", got)
	}
	if got := resolveKlipspringer("/explicit/klipspringer", true, binaries); got != "/explicit/klipspringer" {
		t.Fatalf("explicit flag = %q", got)
	}
	if got := resolveKlipspringer("", false, runtimeconfig.Binaries{}); got != "klipspringer" {
		t.Fatalf("built-in name = %q", got)
	}
}

// A plan's ready file sits at the run root; a route step's sits under steps/.
// Both recover the run without the planning receipt, which a live plan lacks.
func TestRunDirForReadyFileRecoversBothLayouts(t *testing.T) {
	run := t.TempDir()
	if err := os.WriteFile(filepath.Join(run, "launch.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	planReady := filepath.Join(run, "ready.json")
	if err := os.WriteFile(planReady, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := runDirForReadyFile(planReady); err != nil || got != run {
		t.Fatalf("plan run = %q, err=%v", got, err)
	}
	stepDir := filepath.Join(run, "steps", "planned-1")
	if err := os.MkdirAll(stepDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stepDir, "launch.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stepReady := filepath.Join(stepDir, "ready.json")
	if err := os.WriteFile(stepReady, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := runDirForReadyFile(stepReady); err != nil || got != run {
		t.Fatalf("step run = %q, err=%v", got, err)
	}
	if step := stepForReadyFile(stepReady); step != "planned-1" {
		t.Fatalf("step = %q", step)
	}
	if step := stepForReadyFile(planReady); step != "planning-1" {
		t.Fatalf("plan step = %q", step)
	}
}

func TestStopRefusesAProcessThatIsNotKlipspringer(t *testing.T) {
	runDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(runDir, "launch.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	readyPath := filepath.Join(runDir, "ready.json")
	body, _ := json.Marshal(map[string]any{
		"url": "http://127.0.0.1:1", "sessionID": "ses_not_klipspringer", "pid": os.Getpid(),
	})
	if err := os.WriteFile(readyPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr strings.Builder
	if err := run([]string{"stop", "--ready-file", readyPath}, &stdout, &stderr); err != nil {
		t.Fatalf("stop: %v (%s)", err, stderr.String())
	}
	var report struct {
		PID     int
		Outcome string
	}
	if err := json.Unmarshal([]byte(stdout.String()), &report); err != nil {
		t.Fatalf("report %q: %v", stdout.String(), err)
	}
	if report.PID != os.Getpid() || report.Outcome != "refused" {
		t.Fatalf("report = %+v", report)
	}
}

// waitForArgv waits until the kernel has published the child's exec-time argv,
// so a process identity check does not race the fork's exec.
func waitForArgv(t *testing.T, pid int, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		body, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if err == nil && strings.Contains(strings.ReplaceAll(string(body), "\x00", " "), want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("pid %d never carried %q", pid, want)
}

func startFakeKlipspringer(t *testing.T, runConfig string) *exec.Cmd {
	t.Helper()
	script := `trap 'exit 0' INT; while :; do sleep 0.1; done`
	command := exec.Command("/bin/sh", "-c", script)
	command.Args = []string{"klipspringer", "-c", script, "run", "--run-config", runConfig}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_, _ = command.Process.Wait()
	})
	waitForArgv(t, command.Process.Pid, runConfig)
	return command
}

func stopFixture(t *testing.T) (readyPath, envelope string) {
	t.Helper()
	runDir := t.TempDir()
	stepDir := filepath.Join(runDir, "steps", "planned-1")
	if err := os.MkdirAll(stepDir, 0o700); err != nil {
		t.Fatal(err)
	}
	envelope = filepath.Join(stepDir, "launch.json")
	if err := os.WriteFile(envelope, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	readyPath = filepath.Join(stepDir, "ready.json")
	return readyPath, envelope
}

func processIdentityFieldsForTest(t *testing.T, pid int) (string, string) {
	t.Helper()
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	end := strings.LastIndexByte(text, ')')
	if end < 0 {
		t.Fatalf("malformed stat for %d", pid)
	}
	fields := strings.Fields(text[end+1:])
	if len(fields) < 20 {
		t.Fatalf("short stat for %d", pid)
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		t.Fatal(err)
	}
	return fields[19], strings.TrimSpace(string(boot))
}

func writeReady(t *testing.T, path string, pid int) {
	t.Helper()
	ticks, boot := processIdentityFieldsForTest(t, pid)
	body, _ := json.Marshal(map[string]any{
		"url": "http://127.0.0.1:1", "sessionID": "ses_stop", "pid": pid,
		"supervisor": map[string]any{"pid": pid, "ticksSinceBoot": ticks, "bootId": boot},
	})
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A stale ready file whose pid was reused by another Klipspringer run must not
// signal that other run. The envelope is the identity, not the program name.
func TestStopRefusesAReusedPidForAnotherRun(t *testing.T) {
	readyPath, _ := stopFixture(t)
	other := filepath.Join(t.TempDir(), "launch.json")
	child := startFakeKlipspringer(t, other)
	writeReady(t, readyPath, child.Process.Pid)

	var stdout, stderr strings.Builder
	if err := run([]string{"stop", "--ready-file", readyPath}, &stdout, &stderr); err != nil {
		t.Fatalf("stop: %v (%s)", err, stderr.String())
	}
	var report struct{ Outcome, Message string }
	if err := json.Unmarshal([]byte(stdout.String()), &report); err != nil {
		t.Fatal(err)
	}
	if report.Outcome != "refused" {
		t.Fatalf("report = %+v, want refused", report)
	}
	if err := syscall.Kill(child.Process.Pid, 0); err != nil {
		t.Fatalf("the other run was signalled: %v", err)
	}
}

func TestStopStopsTheRunTheReadyFileNames(t *testing.T) {
	readyPath, envelope := stopFixture(t)
	child := startFakeKlipspringer(t, envelope)
	writeReady(t, readyPath, child.Process.Pid)

	var stdout, stderr strings.Builder
	if err := run([]string{"stop", "--ready-file", readyPath, "--timeout", "3s"}, &stdout, &stderr); err != nil {
		t.Fatalf("stop: %v (%s)", err, stderr.String())
	}
	var report struct{ Outcome string }
	if err := json.Unmarshal([]byte(stdout.String()), &report); err != nil {
		t.Fatal(err)
	}
	if report.Outcome != "stopped" {
		t.Fatalf("report = %+v, want stopped", report)
	}
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the matching run did not exit")
	}
}

func TestRunDirForReadyFileRefusesAStepWithoutAnEnvelope(t *testing.T) {
	run := t.TempDir()
	stepDir := filepath.Join(run, "steps", "planned-1")
	if err := os.MkdirAll(stepDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(stepDir, "ready.json")
	if err := os.WriteFile(ready, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runDirForReadyFile(ready); err == nil {
		t.Fatal("a step directory without launch.json was accepted as a run")
	}
}

func TestUsageAdvertisesTheCurrentDependencyAndDecisionFlags(t *testing.T) {
	if strings.Contains(usage, "completed|abandoned") {
		t.Fatal("usage advertises the retired completed/abandoned wake tokens")
	}
	if !strings.Contains(usage, "--wake-when terminal|outcome") {
		t.Fatal("usage does not advertise the current wake condition")
	}
	if !strings.Contains(usage, "--decision-file PATH") {
		t.Fatal("usage does not advertise the decision file")
	}
}

// The live pause/resume control rides the ready-file path, while the existing
// route resume remains selected by its --run/--accept invocation.
func TestPauseAndResumeControlALiveStepByReadyFile(t *testing.T) {
	runDir := t.TempDir()
	stepDir := filepath.Join(runDir, "steps", "planned-1")
	if err := os.MkdirAll(stepDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stepDir, "launch.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	readyPath := filepath.Join(stepDir, "ready.json")
	body, _ := json.Marshal(map[string]any{
		"url": "http://127.0.0.1:1", "sessionID": "ses_control", "pid": os.Getpid(),
	})
	if err := os.WriteFile(readyPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	argsPath := filepath.Join(t.TempDir(), "args.txt")
	binary := filepath.Join(t.TempDir(), "klipspringer")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsPath + "\ncase \"$1\" in\n  pause) printf '{\"paused\":true}\\n' ;;\n  resume) printf '{\"paused\":false}\\n' ;;\n  *) exit 9 ;;\nesac\n"
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"pause", "resume"} {
		var stdout, stderr strings.Builder
		if err := run([]string{action, "--ready-file", readyPath, "--klipspringer", binary}, &stdout, &stderr); err != nil {
			t.Fatalf("%s: %v (%s)", action, err, stderr.String())
		}
		wantPaused := action == "pause"
		want := fmt.Sprintf("%s planned-1 ses_control paused=%t\n", action, wantPaused)
		if stdout.String() != want {
			t.Fatalf("%s stdout = %q, want %q", action, stdout.String(), want)
		}
		args, err := os.ReadFile(argsPath)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(strings.Fields(string(args)), " "); got != action+" --ready-file "+readyPath {
			t.Fatalf("%s called klipspringer as %q", action, got)
		}
	}
}

func TestResumeWithoutAReadyFileStillSelectsTheRouteResume(t *testing.T) {
	var stdout, stderr strings.Builder
	err := run([]string{"resume", "--run", t.TempDir()}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "--accept evidence is required") {
		t.Fatalf("route resume dispatch = %v", err)
	}
}

func TestStatusReadyFilePrintsJSON(t *testing.T) {
	runDir := t.TempDir()
	stepDir := filepath.Join(runDir, "steps", "planned-1")
	if err := os.MkdirAll(stepDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stepDir, "launch.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	readyPath := filepath.Join(stepDir, "ready.json")
	body, _ := json.Marshal(map[string]any{
		"url": "http://127.0.0.1:1", "sessionID": "ses_status", "pid": os.Getpid(),
	})
	if err := os.WriteFile(readyPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	response, _ := json.Marshal(map[string]any{
		"readyFile": readyPath, "pid": os.Getpid(), "sessionID": "ses_status",
		"alive": true, "paused": true, "agent": map[string]any{"state": "paused", "verdict": "paused"},
	})
	binary := filepath.Join(t.TempDir(), "klipspringer")
	script := "#!/bin/sh\ncat <<'EOF'\n" + string(response) + "\nEOF\n"
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr strings.Builder
	if err := run([]string{"status", "--ready-file", readyPath, "--json", "--klipspringer", binary}, &stdout, &stderr); err != nil {
		t.Fatalf("status: %v (%s)", err, stderr.String())
	}
	var report execution.InstanceStatusReport
	if err := json.Unmarshal([]byte(stdout.String()), &report); err != nil {
		t.Fatalf("status json: %v (%s)", err, stdout.String())
	}
	if report.StepID != "planned-1" || report.RunDir != runDir || report.Klipspringer == nil || !report.Klipspringer.Paused {
		t.Fatalf("report = %+v", report)
	}
}

func TestStatusRequiresExactlyOneTarget(t *testing.T) {
	var stdout, stderr strings.Builder
	if err := run([]string{"status"}, &stdout, &stderr); err == nil {
		t.Fatal("status accepted no target")
	}
	if err := run([]string{"status", "--run", "/run", "--ready-file", "/ready.json"}, &stdout, &stderr); err == nil {
		t.Fatal("status accepted both targets")
	}
}
