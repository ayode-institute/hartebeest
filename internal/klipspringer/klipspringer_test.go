// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package klipspringer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/lifecycle"
)

func TestEncodeNamesEveryRunOption(t *testing.T) {
	directory := t.TempDir()
	options := Options{
		Binary:           "klipspringer",
		ConfigPath:       filepath.Join(directory, "projection.json"),
		InstructionsPath: filepath.Join(directory, "manifest.json"),
		StateRoot:        filepath.Join(directory, "state"),
		SassabyRoot:      filepath.Join(directory, "mount"),
		ProjectDirectory: directory,
		ReadyFile:        filepath.Join(directory, "ready.json"),
		PromptFile:       filepath.Join(directory, "prompt.txt"),
		Report:           filepath.Join(directory, "report.json"),
		ProviderID:       "modelrouter",
	}
	encoded, err := Encode(options)
	if err != nil {
		t.Fatal(err)
	}
	var envelope Envelope
	if err := json.Unmarshal(encoded, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Version != EnvelopeVersion {
		t.Fatalf("version %d", envelope.Version)
	}
	for _, key := range []string{"config", "instructions", "state-root", "sassaby-root", "projectDirectory", "ready-file", "prompt-file", "report", "opencode", "blesbok", "provider-id"} {
		if _, ok := envelope.Options[key]; !ok {
			t.Fatalf("envelope is missing %q: %v", key, envelope.Options)
		}
	}
	if _, err := Encode(Options{Binary: "klipspringer", ConfigPath: "relative.json", InstructionsPath: options.InstructionsPath, StateRoot: options.StateRoot, SassabyRoot: options.SassabyRoot, ProjectDirectory: options.ProjectDirectory, ReadyFile: options.ReadyFile}); err == nil {
		t.Fatal("a relative path was accepted")
	}
}

// A storage-v2 launch names the issue state and log directories; a legacy
// launch keeps exactly the old envelope, so an older Klipspringer still accepts
// it.
// The local runtime policy reaches the child through the launch envelope: the
// scratch filesystem and the ordered environment entries.
func TestEncodeCarriesTheRuntimePolicy(t *testing.T) {
	directory := t.TempDir()
	options := Options{
		Binary:           "klipspringer",
		ConfigPath:       filepath.Join(directory, "projection.json"),
		InstructionsPath: filepath.Join(directory, "manifest.json"),
		StateRoot:        filepath.Join(directory, "state"),
		SassabyRoot:      filepath.Join(directory, "mount"),
		ProjectDirectory: directory,
		ReadyFile:        filepath.Join(directory, "ready.json"),
		TmpRoot:          "/var/tmp/eland",
		ChildEnvironment: []string{"GOTMPDIR=replace:/home/u/.cache/gotmp"},
	}
	encoded, err := Encode(options)
	if err != nil {
		t.Fatal(err)
	}
	var envelope Envelope
	if err := json.Unmarshal(encoded, &envelope); err != nil {
		t.Fatal(err)
	}
	if got := envelope.Options["tmpdir-root"]; got != "/var/tmp/eland" {
		t.Fatalf("tmpdir-root = %#v", got)
	}
	entries, ok := envelope.Options["child-environment"].([]any)
	if !ok || len(entries) != 1 || entries[0] != "GOTMPDIR=replace:/home/u/.cache/gotmp" {
		t.Fatalf("child-environment = %#v", envelope.Options["child-environment"])
	}
	if _, err := Encode(Options{Binary: "klipspringer", ConfigPath: options.ConfigPath, InstructionsPath: options.InstructionsPath, StateRoot: options.StateRoot, SassabyRoot: options.SassabyRoot, ProjectDirectory: directory, ReadyFile: options.ReadyFile, TmpRoot: "relative"}); err == nil {
		t.Fatal("a relative tmpdir-root was accepted")
	}
}

func TestEncodeCarriesStorageDirectoriesOnlyWhenStorageIsUsed(t *testing.T) {
	directory := t.TempDir()
	options := Options{
		Binary:           "klipspringer",
		ConfigPath:       filepath.Join(directory, "projection.json"),
		InstructionsPath: filepath.Join(directory, "manifest.json"),
		StateRoot:        filepath.Join(directory, "steps", "planning-1", "klipspringer"),
		SassabyRoot:      filepath.Join(directory, "mount"),
		ProjectDirectory: directory,
		ReadyFile:        filepath.Join(directory, "ready.json"),
		StorageRoot:      directory,
		StateDir:         filepath.Join(directory, "state"),
		LogDir:           filepath.Join(directory, "telemetry"),
	}
	encoded, err := Encode(options)
	if err != nil {
		t.Fatal(err)
	}
	var envelope Envelope
	if err := json.Unmarshal(encoded, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Options["storage-root"] != directory ||
		envelope.Options["state-dir"] != filepath.Join(directory, "state") ||
		envelope.Options["log-dir"] != filepath.Join(directory, "telemetry") {
		t.Fatalf("storage options = %v", envelope.Options)
	}
	options.StorageRoot, options.StateDir, options.LogDir = "", "", ""
	encoded, err = Encode(options)
	if err != nil {
		t.Fatal(err)
	}
	envelope = Envelope{}
	if err := json.Unmarshal(encoded, &envelope); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"storage-root", "state-dir", "log-dir"} {
		if _, ok := envelope.Options[key]; ok {
			t.Fatalf("a legacy envelope carries %q: %v", key, envelope.Options)
		}
	}
}

func TestEncodeRequiresAnAddressWithARegistryLeaf(t *testing.T) {
	directory := t.TempDir()
	options := Options{
		Binary:           "klipspringer",
		ConfigPath:       filepath.Join(directory, "projection.json"),
		InstructionsPath: filepath.Join(directory, "manifest.json"),
		StateRoot:        filepath.Join(directory, "state"),
		SassabyRoot:      filepath.Join(directory, "mount"),
		ProjectDirectory: directory,
		ReadyFile:        filepath.Join(directory, "ready.json"),
		RegistryLeaf:     filepath.Join(directory, "leaf"),
	}
	if _, err := Encode(options); err == nil {
		t.Fatal("a registry leaf without an issue or a step was accepted")
	}
	options.Step = "plan-reviewed-4"
	if _, err := Encode(options); err == nil {
		t.Fatal("a registry leaf without a canonical issue was accepted")
	}
	options.IssueRef = "owner/project#7"
	options.AgentObserver = true
	encoded, err := Encode(options)
	if err != nil {
		t.Fatal(err)
	}
	var envelope Envelope
	if err := json.Unmarshal(encoded, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Options["step"] != "plan-reviewed-4" {
		t.Fatalf("step = %v, want plan-reviewed-4", envelope.Options["step"])
	}
	if envelope.Options["issue-ref"] != "owner/project#7" {
		t.Fatalf("issue-ref = %v, want owner/project#7", envelope.Options["issue-ref"])
	}
	if envelope.Options["agent-observer"] != true {
		t.Fatalf("agent-observer = %v, want true", envelope.Options["agent-observer"])
	}
	if envelope.Options["registry-leaf"] != options.RegistryLeaf {
		t.Fatalf("registry leaf = %v", envelope.Options["registry-leaf"])
	}
	// An observer with no leaf has nowhere to publish and is refused.
	options.AgentObserver = true
	options.RegistryLeaf = ""
	options.Step = ""
	options.IssueRef = ""
	if _, err := Encode(options); err == nil {
		t.Fatal("an observer without a leaf was accepted")
	}
}

func TestParseReadyRequiresAUsableSession(t *testing.T) {
	valid := `{"url":"http://127.0.0.1:4096","sessionID":"ses_fixture","runDir":"/tmp/run"}`
	if _, err := ParseReady([]byte(valid)); err != nil {
		t.Fatalf("valid ready file refused: %v", err)
	}
	for name, body := range map[string]string{
		"empty":      ``,
		"no-url":     `{"sessionID":"ses_fixture","runDir":"/tmp/run"}`,
		"bad-scheme": `{"url":"ftp://127.0.0.1:4096","sessionID":"ses_fixture","runDir":"/tmp/run"}`,
		"no-session": `{"url":"http://127.0.0.1:4096","runDir":"/tmp/run"}`,
		"no-run-dir": `{"url":"http://127.0.0.1:4096","sessionID":"ses_fixture","runDir":"relative"}`,
	} {
		if _, err := ParseReady([]byte(body)); err == nil {
			t.Fatalf("%s: unusable ready file accepted", name)
		}
	}
}

func TestLaunchWaitsForReadyAndStops(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture is a POSIX shell script")
	}
	directory := t.TempDir()
	script := writeScript(t, `cfg=""
while [ $# -gt 0 ]; do
  case "$1" in --run-config) cfg="$2"; shift 2 ;; *) shift ;; esac
done
ready=$(sed -n 's/.*"ready-file":"\([^"]*\)".*/\1/p' "$cfg")
printf '%s\n' '{"url":"http://127.0.0.1:4096","sessionID":"ses_fixture","runDir":"/tmp/fixture-run"}' > "$ready"
trap 'exit 0' TERM
while :; do sleep 0.05; done
`)
	options := fixtureOptions(directory, script)
	envelope, err := Encode(options)
	if err != nil {
		t.Fatal(err)
	}
	envelopePath := filepath.Join(directory, "launch.json")
	if err := os.WriteFile(envelopePath, envelope, 0600); err != nil {
		t.Fatal(err)
	}
	session, err := Launch(context.Background(), options, envelopePath)
	if err != nil {
		t.Fatal(err)
	}
	if session.SessionID != "ses_fixture" || session.URL != "http://127.0.0.1:4096" {
		t.Fatalf("session identity: %+v", session)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := session.Stop(ctx); err != nil {
		t.Fatalf("stop: %v", err)
	}
}

func TestLaunchRefusesAnExitedChild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture is a POSIX shell script")
	}
	directory := t.TempDir()
	options := fixtureOptions(directory, writeScript(t, "echo 'the child said why' >&2\nexit 3\n"))
	options.ReadyTimeout = 2 * time.Second
	envelope, err := Encode(options)
	if err != nil {
		t.Fatal(err)
	}
	envelopePath := filepath.Join(directory, "launch.json")
	if err := os.WriteFile(envelopePath, envelope, 0600); err != nil {
		t.Fatal(err)
	}
	_, err = Launch(context.Background(), options, envelopePath)
	if err == nil {
		t.Fatal("a launch whose child exited before ready was accepted")
	}
	// The refusal must carry what the child said, not only its exit status: the
	// operator's ruling on process.go, applied here.
	if !strings.Contains(err.Error(), "stderr:") || !strings.Contains(err.Error(), "the child said why") {
		t.Fatalf("the refusal does not carry the child's stderr: %v", err)
	}
	// AC2: the report names the command it ran and where the child's full output went.
	if !strings.Contains(err.Error(), "command:") || !strings.Contains(err.Error(), options.Binary) {
		t.Fatalf("the refusal does not name the command: %v", err)
	}
	if !strings.Contains(err.Error(), "log: "+options.LogPath) {
		t.Fatalf("the refusal does not name the log path: %v", err)
	}
}

func fixtureOptions(directory, binary string) Options {
	return Options{
		Binary:           binary,
		ConfigPath:       filepath.Join(directory, "projection.json"),
		InstructionsPath: filepath.Join(directory, "manifest.json"),
		StateRoot:        filepath.Join(directory, "state"),
		SassabyRoot:      filepath.Join(directory, "mount"),
		ProjectDirectory: directory,
		ReadyFile:        filepath.Join(directory, "ready.json"),
		LogPath:          filepath.Join(directory, "launch.log"),
		ReadyTimeout:     5 * time.Second,
	}
}

func writeScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-klipspringer")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

// A launch refusal carries the child's captured stderr into the error the route
// journals. A refused live claim is one line on stderr; an error that reports
// only the exit status discards the only fact the operator needs.
func TestLaunchRefusalCarriesTheChildStderr(t *testing.T) {
	dir := t.TempDir()
	binary := writeScript(t, "echo 'blesbok: agent-log: live claim refused: leaf is held by a live instance' >&2\nexit 1\n")
	envelope := filepath.Join(dir, "run-config.json")
	if err := os.WriteFile(envelope, []byte(`{"version":1,"options":{},"parameters":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := Launch(context.Background(), fixtureOptions(dir, binary), envelope)
	if err == nil || !strings.Contains(err.Error(), "live claim refused") {
		t.Fatalf("the launch refusal discarded the child's stderr: %v", err)
	}
	if !strings.Contains(err.Error(), "log: ") {
		t.Fatalf("the launch refusal does not name the log: %v", err)
	}
}

func TestMergeEnvironmentKeepsOneValuePerName(t *testing.T) {
	merged := mergeEnvironment([]string{"A=1", "B=2"}, []string{"B=3", "C=4"})
	joined := strings.Join(merged, ",")
	if joined != "A=1,B=3,C=4" {
		t.Fatalf("merged environment %q", joined)
	}
}

// A refused step must not leave the instance's children running: the gateway and
// the runtime outlive the Klipspringer process, and a run nobody reads still
// bills for their calls.
func TestForceStopTerminatesTheRecordedChildren(t *testing.T) {
	start := func() *exec.Cmd {
		command := exec.Command("sleep", "300")
		if err := command.Start(); err != nil {
			t.Fatalf("start fixture: %v", err)
		}
		return command
	}
	// The primary carries a child of its own: a killed supervisor must not leave
	// its run process behind.
	primary := exec.Command("sh", "-c", "sleep 300 & wait")
	if err := primary.Start(); err != nil {
		t.Fatalf("start fixture: %v", err)
	}
	gateway, runtime := start(), start()
	t.Cleanup(func() {
		for _, command := range []*exec.Cmd{primary, gateway, runtime} {
			_ = command.Process.Kill()
			_, _ = command.Process.Wait()
		}
	})
	primaryID, err := readProcessIdentity(primary.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	gatewayID, err := readProcessIdentity(gateway.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	runtimeID, err := readProcessIdentity(runtime.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	session := &Session{command: primary, identity: primaryID}
	session.Ready.Gateway.PID = gateway.Process.Pid
	session.Ready.Gateway.StartTicks = strconv.FormatUint(gatewayID.Ticks, 10)
	session.Ready.OpenCode.PID = runtime.Process.Pid
	session.Ready.OpenCode.TicksSinceBoot = strconv.FormatUint(runtimeID.Ticks, 10)
	session.Ready.OpenCode.BootID = runtimeID.Boot
	session.Ready.SupervisorIdentity = primaryID

	// Record the descendant BEFORE the kill: afterwards there is nothing to find.
	var children []int
	for attempt := 0; attempt < 100 && len(children) == 0; attempt++ {
		children = descendants(primary.Process.Pid)
		if len(children) == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if len(children) == 0 {
		t.Fatal("SETUP: the fixture has no child to prove the descendant walk")
	}
	if err := session.ForceStop(2 * time.Second); err != nil {
		t.Fatalf("ForceStop: %v", err)
	}
	for name, pid := range map[string]int{
		"klipspringer": primary.Process.Pid,
		"gateway":      gateway.Process.Pid,
		"runtime":      runtime.Process.Pid,
	} {
		if anyAlive([]int{pid}) {
			t.Fatalf("%s (%d) survived ForceStop", name, pid)
		}
	}
	for _, child := range children {
		if anyAlive([]int{child}) {
			t.Fatalf("descendant %d survived ForceStop", child)
		}
	}
}

// The step's MCP declaration travels in the envelope: Klipspringer builds and
// starts exactly what the route declared, so the path must be absolute and the
// key must be present when a step declares servers.
func TestEncodeCarriesTheWorktreeMCPDeclaration(t *testing.T) {
	directory := t.TempDir()
	base := Options{
		Binary: "klipspringer", ConfigPath: filepath.Join(directory, "projection.json"),
		InstructionsPath: filepath.Join(directory, "manifest.json"),
		StateRoot:        filepath.Join(directory, "state"), SassabyRoot: filepath.Join(directory, "mount"),
		ProjectDirectory: directory, ReadyFile: filepath.Join(directory, "ready.json"),
	}
	declaration := filepath.Join(directory, "mcp.worktree.json")
	base.MCPWorktreePath = declaration
	encoded, err := Encode(base)
	if err != nil {
		t.Fatal(err)
	}
	var envelope Envelope
	if err := json.Unmarshal(encoded, &envelope); err != nil {
		t.Fatal(err)
	}
	if got, _ := envelope.Options["mcp-worktree"].(string); got != declaration {
		t.Fatalf("mcp-worktree = %v, want %q", envelope.Options["mcp-worktree"], declaration)
	}
	base.MCPWorktreePath = "mcp.worktree.json"
	if _, err := Encode(base); err == nil {
		t.Fatal("a relative declaration path was accepted")
	}
}

func TestEncodeCarriesTheMCPAllowlistDocument(t *testing.T) {
	directory := t.TempDir()
	base := Options{
		Binary: "klipspringer", ConfigPath: filepath.Join(directory, "projection.json"),
		InstructionsPath: filepath.Join(directory, "manifest.json"),
		StateRoot:        filepath.Join(directory, "state"), SassabyRoot: filepath.Join(directory, "mount"),
		ProjectDirectory: directory, ReadyFile: filepath.Join(directory, "ready.json"),
	}
	allowlist := filepath.Join(directory, "mcp.allowlist.json")
	base.MCPAllowlistPath = allowlist
	encoded, err := Encode(base)
	if err != nil {
		t.Fatal(err)
	}
	var envelope Envelope
	if err := json.Unmarshal(encoded, &envelope); err != nil {
		t.Fatal(err)
	}
	if got, _ := envelope.Options["mcp-allowlist"].(string); got != allowlist {
		t.Fatalf("mcp-allowlist = %v, want %q", got, allowlist)
	}
	base.MCPAllowlistPath = "mcp.allowlist.json"
	if _, err := Encode(base); err == nil {
		t.Fatal("a relative allowlist path was accepted")
	}
}

func lifecycleLaunchDelta(t *testing.T) *lifecycle.Delta {
	t.Helper()
	t.Setenv("LIFECYCLE_LAUNCH_UNSET", "inherited-value")
	work := t.TempDir()
	path := filepath.Join(work, lifecycle.EnvironmentScript)
	body := "export LIFECYCLE_LAUNCH_MARKER=marker-value\nunset LIFECYCLE_LAUNCH_UNSET\n"
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	result, delta := lifecycle.Source(context.Background(), lifecycle.Script{Name: lifecycle.EnvironmentScript, Path: path, SHA256: hex.EncodeToString(sum[:])}, work, t.TempDir(), nil, lifecycle.Timeouts{Environment: 2 * time.Second, Grace: 20 * time.Millisecond})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	return delta
}

func buildLifecycleFake(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "fakeklipspringer")
	command := exec.Command("go", "build", "-o", binary, "../planner/testdata/fakeklipspringer")
	command.Dir = "."
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build fake: %v: %s", err, output)
	}
	return binary
}

func launchLifecycleFake(t *testing.T, options Options) *Session {
	t.Helper()
	encoded, err := Encode(options)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(options.ReadyFile), "launch.json")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	session, err := Launch(context.Background(), options, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = session.Stop(ctx)
		_ = session.ForceStop(time.Second)
	})
	return session
}

func parseLifecycleEnvDump(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
}

func environmentValues(entries []string, name string) []string {
	var values []string
	prefix := name + "="
	for _, entry := range entries {
		if strings.HasPrefix(entry, prefix) {
			values = append(values, strings.TrimPrefix(entry, prefix))
		}
	}
	return values
}

func TestLaunchCarriesTheHookedDeltaToTheAgentAndItsChild(t *testing.T) {
	delta := lifecycleLaunchDelta(t)
	dir := t.TempDir()
	dump := filepath.Join(t.TempDir(), "child.env")
	options := fixtureOptions(dir, buildLifecycleFake(t))
	options.Env = append(delta.Overrides(), "HARTEBEEST_FAKE_ENV_DUMP="+dump, "HARTEBEEST_FAKE_DIGEST_VARIABLE=LIFECYCLE_LAUNCH_MARKER", "FAKE_URL=http://127.0.0.1:1", "FAKE_RUN_DIR="+dir)
	options.Unset = delta.UnsetNames()
	options.ChildEnvironment = delta.ChildEnvironment(nil)
	session := launchLifecycleFake(t, options)
	if values := environmentValues(session.command.Env, "LIFECYCLE_LAUNCH_MARKER"); len(values) != 1 || values[0] != "marker-value" {
		t.Fatalf("parent marker = %v", values)
	}
	child := parseLifecycleEnvDump(t, dump)
	if values := environmentValues(child, "LIFECYCLE_LAUNCH_MARKER"); len(values) != 1 || values[0] != "marker-value" {
		t.Fatalf("child marker = %v", values)
	}
	for _, entries := range [][]string{session.command.Env, child} {
		if values := environmentValues(entries, "LIFECYCLE_LAUNCH_UNSET"); len(values) != 0 {
			t.Fatalf("unset survived: %v", values)
		}
	}
	var ready map[string]any
	if err := json.Unmarshal(session.Ready.Raw, &ready); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("marker-value"))
	if ready["lifecycleDigest"] != hex.EncodeToString(sum[:]) {
		t.Fatalf("recorded digest = %v", ready["lifecycleDigest"])
	}
	if values := environmentValues(options.ChildEnvironment, "LIFECYCLE_LAUNCH_MARKER"); len(values) != 1 || values[0] != "replace:marker-value" {
		t.Fatalf("child-environment marker = %v", options.ChildEnvironment)
	}
}

func TestLaunchRemovesAnUnsetNameFromTheInheritedBase(t *testing.T) {
	t.Setenv("LIFECYCLE_BASE_REMOVE", "remove-me")
	t.Setenv("LIFECYCLE_BASE_KEEP", "keep-me")
	dir := t.TempDir()
	dump := filepath.Join(t.TempDir(), "child.env")
	options := fixtureOptions(dir, buildLifecycleFake(t))
	options.Env = []string{"HARTEBEEST_FAKE_ENV_DUMP=" + dump, "FAKE_URL=http://127.0.0.1:1", "FAKE_RUN_DIR=" + dir}
	options.Unset = []string{"LIFECYCLE_BASE_REMOVE"}
	session := launchLifecycleFake(t, options)
	for _, entries := range [][]string{session.command.Env, parseLifecycleEnvDump(t, dump)} {
		if values := environmentValues(entries, "LIFECYCLE_BASE_REMOVE"); len(values) != 0 {
			t.Fatalf("unset base name survived: %v", values)
		}
		if values := environmentValues(entries, "LIFECYCLE_BASE_KEEP"); len(values) != 1 || values[0] != "keep-me" {
			t.Fatalf("unrelated base name = %v", values)
		}
	}
}

func TestEncodeCarriesTheHookedDeltaInTheChildEnvironment(t *testing.T) {
	delta := lifecycleLaunchDelta(t)
	dir := t.TempDir()
	options := fixtureOptions(dir, "klipspringer")
	options.ChildEnvironment = delta.ChildEnvironment([]string{"OPERATOR=replace:kept"})
	encoded, err := Encode(options)
	if err != nil {
		t.Fatal(err)
	}
	var envelope Envelope
	if err := json.Unmarshal(encoded, &envelope); err != nil {
		t.Fatal(err)
	}
	entries := envelope.Options["child-environment"].([]any)
	counts := map[string]int{}
	for _, entry := range entries {
		text := entry.(string)
		name, _, _ := strings.Cut(text, "=")
		counts[name]++
		if name == "LIFECYCLE_LAUNCH_MARKER" && text != "LIFECYCLE_LAUNCH_MARKER=replace:marker-value" {
			t.Errorf("marker entry = %q", text)
		}
		if name == "LIFECYCLE_LAUNCH_UNSET" && text != "LIFECYCLE_LAUNCH_UNSET=unset" {
			t.Errorf("unset entry = %q", text)
		}
	}
	for _, name := range []string{"LIFECYCLE_LAUNCH_MARKER", "LIFECYCLE_LAUNCH_UNSET", "OPERATOR"} {
		if counts[name] != 1 {
			t.Errorf("%s occurs %d times in %v", name, counts[name], entries)
		}
	}
}

// A stale identity must never signal a live replacement process at the same PID.
func TestForceStopRefusesARecycledPIDReplacement(t *testing.T) {
	live := exec.Command("sleep", "300")
	if err := live.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = live.Process.Kill()
		_, _ = live.Process.Wait()
	})
	current, err := readProcessIdentity(live.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	stale := current
	stale.Ticks++
	session := &Session{
		command:  &exec.Cmd{Process: &os.Process{Pid: live.Process.Pid}},
		identity: stale,
	}
	if err := session.ForceStop(time.Second); err != nil {
		t.Fatalf("ForceStop with stale identity: %v", err)
	}
	if !current.alive() {
		t.Fatal("ForceStop killed a live replacement process at a recycled PID")
	}
}
