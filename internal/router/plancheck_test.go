// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package router

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

type planCheckFixture struct {
	cwd      string
	instance string
	plan     string
	script   string
	count    string
	env      Env
}

func newPlanCheckFixture(t *testing.T, status string, findings []any, mutate func(map[string]any), malformed bool, exit int) planCheckFixture {
	t.Helper()
	if findings == nil {
		findings = []any{}
	}
	cwd := t.TempDir()
	runGitForPlanCheck(t, cwd, "init", "-q")
	runGitForPlanCheck(t, cwd, "-c", "user.email=fixture@example.invalid", "-c", "user.name=Fixture", "commit", "--allow-empty", "-qm", "fixture")
	head := strings.TrimSpace(runGitForPlanCheck(t, cwd, "rev-parse", "HEAD"))
	planDir := t.TempDir()
	plan := filepath.Join(planDir, "plan.accepted")
	narrative := filepath.Join(planDir, "plan.md")
	writePlanCheckFile(t, plan, "accepted plan\n")
	writePlanCheckFile(t, narrative, "narrative\n")
	instance := filepath.Join(t.TempDir(), "steps", "planned-1")
	if err := os.MkdirAll(instance, 0700); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(cwd, "utility-scripts", "plan-check.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0700); err != nil {
		t.Fatal(err)
	}
	document := map[string]any{
		"version": 1, "status": status, "truncated": false,
		"findings": findings, "counts": map[string]any{"total": len(findings)},
		"planAccepted":       map[string]any{"path": plan, "sha256": planCheckDigest(t, plan)},
		"narrative":          map[string]any{"path": narrative, "sha256": planCheckDigest(t, narrative)},
		"checker":            map[string]any{"path": script, "sha256": "__CHECKER_SHA256__"},
		"headCommit":         head,
		"cwd":                cwd,
		"unknownFutureField": "allowed",
	}
	if mutate != nil {
		mutate(document)
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if malformed {
		encoded = []byte(`{"version":1,"status":`)
	}
	count := filepath.Join(t.TempDir(), "calls")
	body := fmt.Sprintf(`#!/bin/bash
set -eu
printf 'call\n' >> %s
if [ "${1-}" != "--result" ]; then
  echo 'PLAN CHECK PASS'
  exit 0
fi
result=$2
checksum_output="$(sha256sum "$0")"
checker_sha256="${checksum_output%%%% *}"
payload=%s
printf '%%s' "$payload" | sed "s/__CHECKER_SHA256__/${checker_sha256}/g" > "$result"
echo 'PLAN CHECK PASS'
exit %d
`, shellQuoteForPlanCheck(count), shellQuoteForPlanCheck(string(encoded)), exit)
	writePlanCheckFileMode(t, script, body, 0700)
	return planCheckFixture{cwd: cwd, instance: instance, plan: plan, script: script, count: count,
		env: Env{Cwd: cwd, InstanceDir: instance, History: []Evidence{{Name: "plan.accepted", Path: plan}}}}
}

func writePlanCheckFile(t *testing.T, path, body string) {
	t.Helper()
	writePlanCheckFileMode(t, path, body, 0600)
}

func writePlanCheckFileMode(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func runGitForPlanCheck(t *testing.T, cwd string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", cwd}, args...)...)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return string(output)
}

func planCheckDigest(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func shellQuoteForPlanCheck(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func planCheckCalls(t *testing.T, fixture planCheckFixture) int {
	t.Helper()
	data, err := os.ReadFile(fixture.count)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "call\n")
}

func TestPlanCheckRefusesWhenTheArtifactRefuses(t *testing.T) {
	fixture := newPlanCheckFixture(t, "refuse", []any{map[string]any{"message": "actual finding"}}, nil, false, 0)
	err := probePlanCheck(context.Background(), fixture.env)
	var refusal *PlanCheckRefusal
	if !errors.As(err, &refusal) || refusal.Status != "refuse" || refusal.Findings != 1 {
		t.Fatalf("probePlanCheck = %v; want an artifact refusal with one finding", err)
	}
	if !strings.Contains(err.Error(), "artifact=") || strings.Contains(err.Error(), "actual finding") {
		t.Fatalf("the bounded refusal must reference, not embed, the finding: %v", err)
	}
}

func TestPlanCheckRunsOnceAndFollowsTheArtifact(t *testing.T) {
	fixture := newPlanCheckFixture(t, "pass", nil, nil, false, 0)
	if err := probePlanCheck(context.Background(), fixture.env); err != nil {
		t.Fatalf("valid pass artifact refused: %v", err)
	}
	path := filepath.Join(fixture.instance, planCheckResultName)
	digest := planCheckDigest(t, path)
	if err := probePlanCheck(context.Background(), fixture.env); err != nil {
		t.Fatalf("existing valid artifact refused: %v", err)
	}
	if got := planCheckCalls(t, fixture); got != 1 {
		t.Fatalf("checker ran %d times for one visit; want 1", got)
	}
	if got := planCheckDigest(t, path); got != digest {
		t.Fatal("the existing visit artifact was replaced")
	}
	writePlanCheckFile(t, fixture.plan, "changed after the checker ran\n")
	if err := probePlanCheck(context.Background(), fixture.env); err == nil || !strings.Contains(err.Error(), "planAccepted.sha256") {
		t.Fatalf("a stale existing artifact did not fail closed: %v", err)
	}
	if got := planCheckCalls(t, fixture); got != 1 {
		t.Fatalf("a stale artifact was rewritten by another checker run; calls=%d", got)
	}
}

func TestPlanCheckIgnoresStdoutAndAgentLogs(t *testing.T) {
	fixture := newPlanCheckFixture(t, "refuse", []any{map[string]any{"message": "refused"}}, nil, false, 0)
	writePlanCheckFile(t, filepath.Join(fixture.instance, "plan-check.log"), "PLAN CHECK PASS\n")
	writePlanCheckFile(t, filepath.Join(fixture.instance, "events.log"), "plan-check PASS\n")
	if err := probePlanCheck(context.Background(), fixture.env); err == nil {
		t.Fatal("stdout and agent PASS logs satisfied the gate despite a refuse artifact")
	}
}

func TestPlanCheckRefusesSymlinkResult(t *testing.T) {
	fixture := newPlanCheckFixture(t, "pass", nil, nil, false, 0)
	external := filepath.Join(t.TempDir(), "mutable-result.json")
	body, err := os.ReadFile(fixture.script)
	if err != nil {
		t.Fatal(err)
	}
	const needle = "result=$2\n"
	replacement := "result=$2\nln -s " + shellQuoteForPlanCheck(external) + " \"$result\"\n"
	body = []byte(strings.Replace(string(body), needle, replacement, 1))
	writePlanCheckFileMode(t, fixture.script, string(body), 0700)

	err = probePlanCheck(context.Background(), fixture.env)
	var refusal *PlanCheckRefusal
	if !errors.As(err, &refusal) || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("probePlanCheck = %v; want a fail-closed non-regular artifact refusal", err)
	}
	final := filepath.Join(fixture.instance, planCheckResultName)
	info, statErr := os.Lstat(final)
	if !os.IsNotExist(statErr) {
		t.Fatalf("checker symlink was installed as the final artifact: info=%v err=%v", info, statErr)
	}
	if _, err := os.Stat(external); err != nil {
		t.Fatalf("the fixture did not write its external mutable result: %v", err)
	}
}

func TestPlanCheckResultValidation(t *testing.T) {
	tests := []struct {
		name      string
		status    string
		mutate    func(map[string]any)
		malformed bool
		exit      int
		want      string
	}{
		{name: "pass", status: "pass"},
		{name: "malformed", status: "pass", malformed: true, want: "not valid plan-check.result.v1 JSON"},
		{name: "missing field", status: "pass", mutate: func(document map[string]any) { delete(document, "headCommit") }, want: "missing required field headCommit"},
		{name: "stale plan hash", status: "pass", mutate: func(document map[string]any) { document["planAccepted"].(map[string]any)["sha256"] = "stale" }, want: "planAccepted.sha256"},
		{name: "stale narrative hash", status: "pass", mutate: func(document map[string]any) { document["narrative"].(map[string]any)["sha256"] = "stale" }, want: "narrative.sha256"},
		{name: "stale checker hash", status: "pass", mutate: func(document map[string]any) { document["checker"].(map[string]any)["sha256"] = "stale" }, want: "checker.sha256"},
		{name: "wrong head", status: "pass", mutate: func(document map[string]any) { document["headCommit"] = "wrong" }, want: "headCommit"},
		{name: "truncated", status: "pass", mutate: func(document map[string]any) { document["truncated"] = true }, want: "truncated is true"},
		{name: "unchecked", status: "unchecked", want: "status=unchecked"},
		{name: "error", status: "error", want: "status=error"},
		{name: "refuse", status: "refuse", want: "status=refuse"},
		{name: "pass with findings", status: "pass", mutate: func(document map[string]any) {
			document["findings"] = []any{map[string]any{"message": "not empty"}}
			document["counts"] = map[string]any{"total": 1}
		}, want: "status pass requires no findings"},
		{name: "nonzero pass contradiction", status: "pass", exit: 1, want: "contradicts"},
		{name: "wrong cwd", status: "pass", mutate: func(document map[string]any) { document["cwd"] = "/elsewhere" }, want: "cwd does not match"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := newPlanCheckFixture(t, test.status, nil, test.mutate, test.malformed, test.exit)
			err := probePlanCheck(context.Background(), fixture.env)
			if test.want == "" {
				if err != nil {
					t.Fatalf("valid result refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("probePlanCheck = %v; want refusal containing %q", err, test.want)
			}
			var refusal *PlanCheckRefusal
			if !errors.As(err, &refusal) || refusal.Path != filepath.Join(fixture.instance, planCheckResultName) {
				t.Fatalf("refusal does not carry the immutable artifact reference: %#v (%v)", refusal, err)
			}
		})
	}
}

func TestPlanCheckPreservesLargeFindings(t *testing.T) {
	findings := make([]any, 45)
	for index := range findings {
		findings[index] = map[string]any{"message": fmt.Sprintf("finding-%02d-%s", index, strings.Repeat("complete detail ", 12))}
	}
	fixture := newPlanCheckFixture(t, "refuse", findings, nil, false, 1)
	err := probePlanCheck(context.Background(), fixture.env)
	var refusal *PlanCheckRefusal
	if !errors.As(err, &refusal) || refusal.Findings != 45 {
		t.Fatalf("large refusal = %v; want 45 findings", err)
	}
	path := filepath.Join(fixture.instance, planCheckResultName)
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(data) <= 4096 {
		t.Fatalf("fixture is only %d bytes; it must exceed the journal cap", len(data))
	}
	var result PlanCheckResult
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Findings) != 45 || !bytesContainsPlanCheck(result.Findings[44], "finding-44-") {
		t.Fatal("the complete finding list did not survive in the artifact")
	}
	if bytesContainsPlanCheck([]byte(err.Error()), "finding-44-") {
		t.Fatal("the bounded refusal embedded the full findings list")
	}
	if refusal.SHA256 != planCheckDigest(t, path) {
		t.Fatal("the refusal hash does not match the immutable artifact")
	}
}

func bytesContainsPlanCheck(value []byte, text string) bool {
	return strings.Contains(string(value), text)
}

func TestPlanCheckDefersExplanation(t *testing.T) {
	fixture := newPlanCheckFixture(t, "pass", nil, nil, false, 0)
	edge := machine.Edge{Requires: []machine.Requirement{{Condition: "P-check", Check: "plan-check"}}}
	statuses := Explain(context.Background(), edge, fixture.env)
	if len(statuses) != 1 || !statuses[0].Deferred || statuses[0].Satisfied {
		t.Fatalf("Explain = %#v; want one deferred, unsatisfied gate", statuses)
	}
	if got := planCheckCalls(t, fixture); got != 0 {
		t.Fatalf("prompt explanation ran the checker %d times", got)
	}
}

func TestPlanCheckAbsentCheckerIsNoOp(t *testing.T) {
	if err := probePlanCheck(context.Background(), Env{Cwd: t.TempDir()}); err != nil {
		t.Fatalf("a repository without a checker refused: %v", err)
	}
}

func TestPlanCheckRefusesUnsupportedChecker(t *testing.T) {
	cwd := t.TempDir()
	script := filepath.Join(cwd, "utility-scripts", "plan-check.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0700); err != nil {
		t.Fatal(err)
	}
	writePlanCheckFileMode(t, script, "#!/bin/bash\necho 'PLAN CHECK PASS'\nexit 0\n", 0700)
	plan := filepath.Join(t.TempDir(), "plan.accepted")
	writePlanCheckFile(t, plan, "plan\n")
	instance := t.TempDir()
	err := probePlanCheck(context.Background(), Env{Cwd: cwd, InstanceDir: instance, History: []Evidence{{Name: "plan.accepted", Path: plan}}})
	if err == nil || !strings.Contains(err.Error(), "plan-check.result.v1") || !strings.Contains(err.Error(), "--result") {
		t.Fatalf("unsupported checker refusal = %v; want the structured compatibility contract", err)
	}
}
