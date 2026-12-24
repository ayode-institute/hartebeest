// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package planner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/packet"
	"github.com/ayode-institute/hartebeest/internal/preflight"
)

func TestFreshWorktreeWithoutIndexIsPreparedBeforeLaunch(t *testing.T) {
	fixture := newPreflightPlannerFixture(t)
	const secret = "fresh-worktree-leak-marker-value"
	launchMarker := filepath.Join(t.TempDir(), "planner-launched")
	fixture.options.Env = append(fixture.options.Env,
		"LEAK_MARKER="+secret,
		"FAKE_LAUNCH_MARKER="+launchMarker,
	)

	homeDigest := sha256.Sum256([]byte(filepath.Clean(fixture.root)))
	expectedHome := filepath.Join(fixture.options.StateRoot, "preflight", hex.EncodeToString(homeDigest[:])[:16], "puku-home")
	if _, err := os.Stat(expectedHome); !os.IsNotExist(err) {
		t.Fatalf("the fresh fixture already has a puku home at %s: %v", expectedHome, err)
	}

	outcome, err := Plan(context.Background(), fixture.options)
	if err != nil || outcome == nil || outcome.Route == nil || outcome.Refusal != nil {
		t.Fatalf("Plan = %+v, %v", outcome, err)
	}
	if _, err := os.Stat(launchMarker); err != nil {
		t.Fatalf("the fake planner did not launch: %v", err)
	}
	_, record, raw := readPlannerPreparation(t, outcome)
	if record.Config.Source == "" || !strings.HasPrefix(record.Config.Source, "git:"+record.Head+":") || !record.Config.Tracked || !record.Config.Clean {
		t.Fatalf("config provenance = %+v", record.Config)
	}
	if record.Puku.Home != expectedHome || record.Puku.HomeSource != "preparation" || !record.Puku.Built || record.Puku.Refreshed {
		t.Fatalf("fresh puku preparation = %+v; want one build in %s", record.Puku, expectedHome)
	}
	if got := plannerIndexCommandCount(record, "build"); got != 1 {
		t.Fatalf("index build command count = %d, want exactly one; commands = %+v", got, record.Commands)
	}
	if got := plannerIndexCommandCount(record, "refresh"); got != 0 {
		t.Fatalf("a fresh index was refreshed %d times; commands = %+v", got, record.Commands)
	}
	if record.Puku.IndexCommit != record.Head || record.Puku.IndexPath == "" || record.Puku.IndexSHA256 == "" {
		t.Fatalf("index was not bound to the worktree HEAD: %+v", record.Puku)
	}
	indexInfo, err := os.Stat(record.Puku.IndexPath)
	if err != nil || !indexInfo.Mode().IsRegular() {
		t.Fatalf("fresh index is not a regular file at %s: %v", record.Puku.IndexPath, err)
	}
	index, err := os.ReadFile(record.Puku.IndexPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := plannerDigest(index); got != record.Puku.IndexSHA256 {
		t.Fatalf("index digest = %s, record says %s", got, record.Puku.IndexSHA256)
	}
	if !pathWithinPlannerRun(record.Puku.IndexPath, record.Puku.Home) {
		t.Fatalf("index path %s is outside the preparation-pinned home %s", record.Puku.IndexPath, record.Puku.Home)
	}
	if record.Provider.Status == "" || record.Provider.Digest == "" {
		t.Fatalf("provider readiness was not recorded: %+v", record.Provider)
	}
	if record.Events.Action != "seeded" || record.Events.Path == "" {
		t.Fatalf("events preparation = %+v", record.Events)
	}
	events, err := os.ReadFile(record.Events.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(events, []byte("# Issue event log — owner/project#120\n")) {
		t.Fatalf("events log has the wrong issue header: %q", events)
	}
	for name, data := range map[string][]byte{"preparation record": raw, "events log": events} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatalf("%s contains the LEAK_MARKER value", name)
		}
	}
}

func TestTopLevelEnvironmentReachesThePlannerLaunch(t *testing.T) {
	fixture := newPreflightPlannerFixture(t)
	unsetPlannerPreflightVariable(t, "KLIP_PLANNER_PREFLIGHT_SCRIPT_VALUE")
	const (
		topLevelValue = "top-level-environment-value"
		secret        = "top-level-secret-leak-marker"
	)
	environment := "export ROOT_DIRECTORY=\"$PWD\"\n" +
		"export PLANNER_TOP_LEVEL_MARKER='" + topLevelValue + "'\n" +
		"export PLANNER_OPERATOR_PRECEDENCE='script-must-not-win'\n" +
		"export LEAK_MARKER='" + secret + "'\n" +
		"export PUKU_HOME='/script-puku-home-must-not-win'\n" +
		"export KLIP_PLANNER_PREFLIGHT_SCRIPT_VALUE='reserved-name-must-not-win'\n"
	writePlannerScript(t, fixture.root, "environment.sh", environment)
	dump := filepath.Join(t.TempDir(), "planner.env")
	fixture.options.Env = append(fixture.options.Env,
		"HARTEBEEST_FAKE_ENV_DUMP="+dump,
		"PLANNER_OPERATOR_PRECEDENCE=operator-value",
	)

	outcome, err := Plan(context.Background(), fixture.options)
	if err != nil || outcome == nil || outcome.Route == nil || outcome.Refusal != nil {
		t.Fatalf("Plan = %+v, %v", outcome, err)
	}
	_, record, raw := readPlannerPreparation(t, outcome)
	environmentDump := readPlannerEnvironmentDump(t, dump)
	for name, want := range map[string]string{
		"ROOT_DIRECTORY":              fixture.root,
		"PLANNER_TOP_LEVEL_MARKER":    topLevelValue,
		"PLANNER_OPERATOR_PRECEDENCE": "operator-value",
		"LEAK_MARKER":                 secret,
		"PUKU_HOME":                   record.Puku.Home,
	} {
		if got := environmentDump[name]; got != want {
			t.Errorf("planner environment %s = %q, want %q", name, got, want)
		}
	}
	if got := environmentDump["PUKU_HOME"]; got == "/script-puku-home-must-not-win" || got == "" {
		t.Errorf("environment.sh displaced the pinned PUKU_HOME: %q", got)
	}
	if got := environmentDump["KLIP_PLANNER_PREFLIGHT_SCRIPT_VALUE"]; got != "" {
		t.Errorf("reserved environment name reached the planner: %q", got)
	}
	for _, name := range []string{"PLANNER_OPERATOR_PRECEDENCE", "PUKU_HOME", "KLIP_PLANNER_PREFLIGHT_SCRIPT_VALUE"} {
		if !slices.Contains(record.Environment.Refused, name) {
			t.Errorf("refused environment names %v do not include %s", record.Environment.Refused, name)
		}
	}
	if record.Environment.DeltaSHA256 == "" {
		t.Fatal("the top-level environment delta has no digest")
	}
	if bytes.Contains(raw, []byte(secret)) {
		t.Fatal("the preparation record contains the top-level secret value")
	}
}

func TestRoutePlanningRunsTopLevelPreparationButNoRoleHooks(t *testing.T) {
	fixture := newPreflightPlannerFixture(t)
	writePlannerScript(t, fixture.root, "environment.sh", ": > \"$PWD/top-level-environment-ran\"\nexport PLANNER_TOP_LEVEL_PREPARATION=ran\n")
	writePlannerScript(t, fixture.root, "init.sh", "printf 'initialized\\n' > \"$PWD/top-level-init-ran\"\n")
	writePlannerScript(t, fixture.root, "de-init.sh", ": > \"$PWD/top-level-deinit-ran\"\n")

	packetDir := filepath.Join(fixture.root, "roles", "route-planner")
	manifestPath := filepath.Join(packetDir, packet.ManifestName)
	rawManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest packet.Manifest
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"environment.sh", "init.sh", "de-init.sh"} {
		body := ": > \"$PWD/role-hook-ran-" + name + "\"\n"
		if name == "init.sh" {
			body += "exit 3\n"
		}
		writePlannerScript(t, packetDir, name, body)
		manifest.Files = append(manifest.Files, packet.File{
			ID: strings.TrimSuffix(name, ".sh"), Source: "packet", Path: name, SHA256: plannerDigest([]byte(body)),
		})
	}
	encodedManifest, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, append(encodedManifest, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	outcome, err := Plan(context.Background(), fixture.options)
	if err != nil || outcome == nil || outcome.Route == nil || outcome.Refusal != nil {
		t.Fatalf("Plan = %+v, %v", outcome, err)
	}
	for _, name := range []string{"top-level-environment-ran", "top-level-init-ran"} {
		if _, err := os.Stat(filepath.Join(fixture.root, name)); err != nil {
			t.Errorf("top-level preparation did not produce %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(fixture.root, "top-level-deinit-ran")); !os.IsNotExist(err) {
		t.Errorf("planning ran terminal-only top-level de-init.sh: %v", err)
	}
	for _, name := range []string{"environment.sh", "init.sh", "de-init.sh"} {
		if _, err := os.Stat(filepath.Join(fixture.root, "role-hook-ran-"+name)); !os.IsNotExist(err) {
			t.Errorf("route planning ran role hook %s: %v", name, err)
		}
	}
	_, record, _ := readPlannerPreparation(t, outcome)
	if len(record.Commands) == 0 || record.Commands[0].Name != "init" {
		t.Fatalf("top-level init.sh is not the preparation command: %+v", record.Commands)
	}
}

func TestPreparationRecordIsFrozenAsARunInput(t *testing.T) {
	fixture := newPreflightPlannerFixture(t)
	const secret = "frozen-environment-value-that-must-not-be-recorded"
	scripts := map[string]string{
		"environment.sh": "export PLANNER_FROZEN_VALUE='" + secret + "'\n",
		"init.sh":        "printf 'initialized\\n' > \"$PWD/frozen-init-ran\"\n",
		"de-init.sh":     ":\n",
	}
	for name, body := range scripts {
		writePlannerScript(t, fixture.root, name, body)
	}

	outcome, err := Plan(context.Background(), fixture.options)
	if err != nil || outcome == nil || outcome.Route == nil || outcome.Refusal != nil {
		t.Fatalf("Plan = %+v, %v", outcome, err)
	}
	planning, record, raw := readPlannerPreparation(t, outcome)
	summary := planning.Preflight
	planningBytes, err := os.ReadFile(filepath.Join(outcome.RunDir, "planning.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(planningBytes) >= preflight.MaxPreparationRecordBytes {
		t.Fatalf("planning.json embeds the full preparation record: %d bytes", len(planningBytes))
	}
	if summary.RecordPath != "preparation.json" {
		t.Fatalf("legacy frozen input path = %q, want preparation.json", summary.RecordPath)
	}
	if record.RunID != planning.RunID || record.Worktree != summary.Worktree || record.Head != summary.Head {
		t.Fatalf("frozen record and summary disagree: record=%+v summary=%+v", record, summary)
	}
	if summary.ConfigPath != record.Config.Path || summary.ConfigSHA256 != record.Config.SHA256 || summary.ConfigSHA256 == "" {
		t.Fatalf("config summary does not authenticate the frozen record: %+v", summary)
	}
	if summary.DeltaSHA256 == "" || summary.DeltaSHA256 != record.Environment.DeltaSHA256 {
		t.Fatalf("summary delta %q differs from record delta %q", summary.DeltaSHA256, record.Environment.DeltaSHA256)
	}
	if got := plannerEnvironmentDeltaDigest(t, record.Environment); got != summary.DeltaSHA256 {
		t.Fatalf("environment delta digest = %s, want independently computed %s", summary.DeltaSHA256, got)
	}
	if summary.IndexPath != record.Puku.IndexPath || summary.IndexSHA256 != record.Puku.IndexSHA256 || summary.IndexCommit != record.Puku.IndexCommit {
		t.Fatalf("index summary does not match the frozen record: summary=%+v puku=%+v", summary, record.Puku)
	}

	scriptDigests := map[string]string{}
	for _, script := range record.Scripts {
		scriptDigests[script.Name] = script.SHA256
	}
	for name, got := range map[string]string{
		"environment.sh": summary.EnvironmentScriptSHA256,
		"init.sh":        summary.InitScriptSHA256,
		"de-init.sh":     summary.DeinitScriptSHA256,
	} {
		want := plannerDigest([]byte(scripts[name]))
		if got == "" || got != want || scriptDigests[name] != want {
			t.Errorf("%s digest summary=%q record=%q file=%q", name, got, scriptDigests[name], want)
		}
	}
	if !slices.ContainsFunc(record.Environment.Added, func(value preflight.EnvironmentValue) bool {
		return value.Name == "PLANNER_FROZEN_VALUE" && value.SHA256 == plannerDigest([]byte(secret))
	}) {
		t.Fatalf("frozen environment does not contain the named value digest: %+v", record.Environment.Added)
	}
	if bytes.Contains(raw, []byte(secret)) {
		t.Fatal("the frozen preparation input contains an environment value")
	}

	manifestBytes, err := os.ReadFile(filepath.Join(outcome.RunDir, "inputs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Inputs []struct {
			Name   string `json:"name"`
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
			Bytes  int64  `json:"bytes"`
		} `json:"inputs"`
	}
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, input := range manifest.Inputs {
		if input.Name != "preparation.json" {
			continue
		}
		found = true
		if input.Path != summary.RecordPath || input.SHA256 != summary.RecordSHA256 || input.Bytes != summary.RecordBytes {
			t.Fatalf("run manifest input = %+v, summary = %+v", input, summary)
		}
	}
	if !found {
		t.Fatal("inputs.json does not name preparation.json as a frozen run input")
	}
}

type preflightPlannerFixture struct {
	root    string
	options Options
}

func newPreflightPlannerFixture(t *testing.T) *preflightPlannerFixture {
	t.Helper()
	root := t.TempDir()
	copyPlannerExamples(t, "../../examples", root)
	for _, args := range [][]string{
		{"init"},
		{"add", "."},
		{"-c", "user.email=fixture@example.invalid", "-c", "user.name=Fixture", "-c", "commit.gpgsign=false", "commit", "-m", "fixture"},
	} {
		command := exec.Command("git", args...)
		command.Dir = root
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	unsetPlannerPreflightVariable(t, "PUKU_HOME")

	configPath := filepath.Join(root, "agents.json")
	machinePath := filepath.Join(root, "machine.json")
	options := fixture(t, string(routeDocument(t, machinePath, "Resolve the fixture")))
	options.ConfigPath = configPath
	options.MachinePath = machinePath
	options.Cwd = root
	options.IssueRef = "owner/project#120"
	options.Prompt = "Resolve the fixture"
	options.SkipPreflight = false
	options.Preparation = &preflight.Options{
		PukuBin: buildPlannerFakePuku(t),
		Timeouts: preflight.Timeouts{
			Environment: 5 * time.Second,
			Init:        5 * time.Second,
			Deinit:      5 * time.Second,
			Prepare:     20 * time.Second,
			MCP:         5 * time.Second,
			Lock:        5 * time.Second,
			Grace:       100 * time.Millisecond,
		},
	}
	return &preflightPlannerFixture{root: root, options: options}
}

func buildPlannerFakePuku(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "puku")
	command := exec.Command("go", "build", "-o", path, "./internal/preflight/testdata/fakepuku")
	command.Dir = "../.."
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build fake puku: %v: %s", err, output)
	}
	return path
}

func unsetPlannerPreflightVariable(t *testing.T, name string) {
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

func writePlannerScript(t *testing.T, directory, name, body string) {
	t.Helper()
	mode := os.FileMode(0o700)
	if name == "environment.sh" {
		mode = 0o600
	}
	if err := os.WriteFile(filepath.Join(directory, name), []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func readPlannerPreparation(t *testing.T, outcome *Outcome) (planningRecord, preflight.Record, []byte) {
	t.Helper()
	planningBytes, err := os.ReadFile(filepath.Join(outcome.RunDir, "planning.json"))
	if err != nil {
		t.Fatal(err)
	}
	var planning planningRecord
	if err := json.Unmarshal(planningBytes, &planning); err != nil {
		t.Fatal(err)
	}
	if planning.Preflight == nil {
		t.Fatal("planning.json has no preparation summary")
	}
	summary := *planning.Preflight
	recordPath := summary.RecordPath
	if !filepath.IsAbs(recordPath) {
		recordPath = filepath.Join(outcome.RunDir, recordPath)
	}
	raw, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatalf("read frozen preparation input: %v", err)
	}
	if got := plannerDigest(raw); got != summary.RecordSHA256 {
		t.Fatalf("frozen preparation digest = %s, summary says %s", got, summary.RecordSHA256)
	}
	if int64(len(raw)) != summary.RecordBytes {
		t.Fatalf("frozen preparation has %d bytes, summary says %d", len(raw), summary.RecordBytes)
	}
	var record preflight.Record
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	if record.Failure != nil {
		t.Fatalf("successful planning froze a failed preparation: %+v", record.Failure)
	}
	return planning, record, raw
}

func plannerEnvironmentDeltaDigest(t *testing.T, environment preflight.EnvironmentRecord) string {
	t.Helper()
	type identity struct {
		Name         string `json:"name"`
		SHA256       string `json:"sha256,omitempty"`
		BeforeSHA256 string `json:"beforeSha256,omitempty"`
	}
	values := []identity{}
	for _, group := range [][]preflight.EnvironmentValue{environment.Added, environment.Changed, environment.Unset} {
		for _, value := range group {
			values = append(values, identity{Name: value.Name, SHA256: value.SHA256, BeforeSHA256: value.BeforeSHA256})
		}
	}
	sort.Slice(values, func(i, j int) bool { return values[i].Name < values[j].Name })
	encoded, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	return plannerDigest(encoded)
}

func readPlannerEnvironmentDump(t *testing.T, path string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	for _, entry := range bytes.Split(raw, []byte{0}) {
		if name, value, ok := bytes.Cut(entry, []byte{'='}); ok {
			values[string(name)] = string(value)
		}
	}
	return values
}

func plannerIndexCommandCount(record preflight.Record, action string) int {
	count := 0
	for _, command := range record.Commands {
		for index := 0; index+1 < len(command.Argv); index++ {
			if command.Argv[index] == "index" && command.Argv[index+1] == action {
				count++
			}
		}
	}
	return count
}

func pathWithinPlannerRun(path, root string) bool {
	relative, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func plannerDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
