// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package router

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
)

const (
	planCheckResultName      = "plan-check.result.json"
	planCheckResultLimit     = 8 << 20
	planCheckGateRefusalKind = "plan-check-gate-refusal"
	planCheckGateDetailLimit = 2000
)

var errPlanCheckDeferred = errors.New("plan-check is deferred until the final plan.accepted is available at entry")

// PlanCheckFile binds one input to its SHA-256 in plan-check.result.v1.
type PlanCheckFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// PlanCheckCounts is the checker-produced finding count.
type PlanCheckCounts struct {
	Total int `json:"total"`
}

// PlanCheckResult is the frozen plan-check.result.v1 contract. Unknown fields
// are intentionally retained by the artifact and ignored by this client.
type PlanCheckResult struct {
	Version      int               `json:"version"`
	Status       string            `json:"status"`
	Truncated    bool              `json:"truncated"`
	Findings     []json.RawMessage `json:"findings"`
	Counts       PlanCheckCounts   `json:"counts"`
	PlanAccepted PlanCheckFile     `json:"planAccepted"`
	Narrative    PlanCheckFile     `json:"narrative"`
	Checker      PlanCheckFile     `json:"checker"`
	HeadCommit   string            `json:"headCommit"`
	Cwd          string            `json:"cwd"`
	Gate         planCheckGate     `json:"gate"`
}

type planCheckGate struct {
	Kind   string `json:"kind"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

type planCheckGateFinding struct {
	ID     string `json:"id"`
	Detail string `json:"detail"`
}

type planCheckGateRefusalResult struct {
	Version   int                    `json:"version"`
	Status    string                 `json:"status"`
	Truncated bool                   `json:"truncated"`
	Findings  []planCheckGateFinding `json:"findings"`
	Counts    PlanCheckCounts        `json:"counts"`
	Gate      planCheckGate          `json:"gate"`
}

// PlanCheckRefusal is a failed gate and its immutable evidence reference. The
// finding list stays in the artifact; Path, SHA256 and Findings are safe to
// carry into the bounded journal reason.
type PlanCheckRefusal struct {
	Path     string
	SHA256   string
	Findings int
	Status   string
	Detail   string
}

func (e *PlanCheckRefusal) Error() string {
	detail := e.Detail
	if detail == "" {
		detail = "the plan-check result did not pass"
	}
	if e.Path == "" {
		return fmt.Sprintf("plan-check status=%s: %s", e.Status, detail)
	}
	return fmt.Sprintf("plan-check status=%s findings=%d artifact=%s sha256=%s: %s",
		e.Status, e.Findings, e.Path, e.SHA256, detail)
}

// runPlanCheck executes at most one checker for a visit. A private regular-file
// copy is installed atomically with no replacement before it is judged or journaled.
func runPlanCheck(ctx context.Context, env Env) error {
	if env.explain {
		return errPlanCheckDeferred
	}
	if strings.TrimSpace(env.Cwd) == "" {
		return fmt.Errorf("the run records no working directory")
	}
	script := filepath.Join(env.Cwd, "utility-scripts", "plan-check.sh")
	info, err := os.Lstat(script)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("could not inspect the plan checker: %v", err)
	}
	if !info.Mode().IsRegular() {
		return newPlanCheckGateRefusal(ctx, env, "", script, "malformed", fmt.Sprintf(
			"checker path %s has mode %s; only a truly absent checker is a no-op", script, info.Mode()))
	}

	plan := ""
	for index := len(env.History) - 1; index >= 0; index-- {
		if env.History[index].Name == "plan.accepted" {
			plan = env.History[index].Path
			break
		}
	}
	if plan == "" {
		return fmt.Errorf("the run produced no plan.accepted")
	}
	if strings.TrimSpace(env.InstanceDir) == "" {
		return fmt.Errorf("plan-check has no per-visit instance directory for plan-check.result.v1")
	}
	final, err := filepath.Abs(filepath.Join(env.InstanceDir, planCheckResultName))
	if err != nil {
		return fmt.Errorf("could not resolve the plan-check artifact path: %v", err)
	}
	if info, err := os.Lstat(final); err == nil {
		if !info.Mode().IsRegular() {
			return &PlanCheckRefusal{Path: final, Status: "malformed", Detail: "existing result artifact is not a regular file"}
		}
		return judgePlanCheckArtifact(ctx, env, final, plan, script, false)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("could not inspect the existing plan-check artifact: %v", err)
	}

	temporary, err := reservePlanCheckTemp(env.InstanceDir)
	if err != nil {
		return fmt.Errorf("could not reserve the per-visit plan-check result: %v", err)
	}
	command := exec.CommandContext(ctx, "bash", script, "--result", temporary, plan)
	command.Dir = env.Cwd
	command.Stdout = io.Discard
	command.Stderr = io.Discard
	runErr := command.Run()
	info, err = os.Lstat(temporary)
	if err != nil {
		_ = os.Remove(temporary)
		return newPlanCheckGateRefusal(ctx, env, plan, script, "unsupported", fmt.Sprintf(
			"checker compatibility: %s did not write plan-check.result.v1; the checker must support --result (no result artifact was written)", script))
	}
	if !info.Mode().IsRegular() {
		_ = os.Remove(temporary)
		return &PlanCheckRefusal{Status: "malformed", Detail: "result artifact is not a regular file; symbolic links and special files are rejected"}
	}
	if err := installPlanCheckArtifact(temporary, final); err != nil {
		_ = os.Remove(temporary)
		if os.IsExist(err) {
			return judgePlanCheckArtifact(ctx, env, final, plan, script, false)
		}
		var refusal *PlanCheckRefusal
		if errors.As(err, &refusal) {
			return refusal
		}
		return fmt.Errorf("could not install the immutable plan-check artifact: %v", err)
	}
	if err := os.Remove(temporary); err != nil {
		return fmt.Errorf("could not remove the plan-check temporary path: %v", err)
	}
	return judgePlanCheckArtifact(ctx, env, final, plan, script, runErr != nil)
}

func installPlanCheckArtifact(temporary, final string) error {
	source, err := os.OpenFile(temporary, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return &PlanCheckRefusal{Status: "malformed", Detail: fmt.Sprintf("result artifact must be a regular file and cannot be a symbolic link: %v", err)}
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return &PlanCheckRefusal{Status: "malformed", Detail: "result artifact is not a regular file"}
	}
	data, err := io.ReadAll(io.LimitReader(source, planCheckResultLimit+1))
	if err != nil {
		return &PlanCheckRefusal{Status: "malformed", Detail: fmt.Sprintf("result artifact cannot be read: %v", err)}
	}
	if len(data) > planCheckResultLimit {
		return &PlanCheckRefusal{Status: "malformed", Detail: fmt.Sprintf("result artifact exceeds the %d-byte limit", planCheckResultLimit)}
	}

	return linkPlanCheckArtifact(data, final)
}

// linkPlanCheckArtifact installs private bytes without replacing an existing
// visit artifact. Both checker and gate-generated results share this path.
func linkPlanCheckArtifact(data []byte, final string) error {
	staging, err := os.CreateTemp(filepath.Dir(final), ".plan-check-result-*.json")
	if err != nil {
		return err
	}
	staged := staging.Name()
	defer os.Remove(staged)
	if _, err := staging.Write(data); err != nil {
		_ = staging.Close()
		return err
	}
	if err := staging.Close(); err != nil {
		return err
	}
	return os.Link(staged, final)
}

func newPlanCheckGateRefusal(ctx context.Context, env Env, plan, script, status, detail string) error {
	detail = boundPlanCheckGateDetail(detail)
	refusal := &PlanCheckRefusal{Status: status, Detail: detail, Findings: 1}
	if strings.TrimSpace(env.InstanceDir) == "" {
		return refusal
	}
	final, err := filepath.Abs(filepath.Join(env.InstanceDir, planCheckResultName))
	if err != nil {
		return fmt.Errorf("plan-check %s refusal (%s); could not resolve the gate refusal artifact: %v", status, detail, err)
	}
	document := planCheckGateRefusalResult{
		Version: 1, Status: status, Truncated: false,
		Findings: []planCheckGateFinding{{ID: "plan-check-" + status, Detail: detail}},
		Counts:   PlanCheckCounts{Total: 1},
		Gate:     planCheckGate{Kind: planCheckGateRefusalKind, Status: status, Detail: detail},
	}
	data, err := json.Marshal(document)
	if err != nil {
		return fmt.Errorf("plan-check %s refusal (%s); could not encode the gate refusal artifact: %v", status, detail, err)
	}
	if err := linkPlanCheckArtifact(data, final); err != nil {
		if os.IsExist(err) {
			info, statErr := os.Lstat(final)
			if statErr != nil {
				return fmt.Errorf("plan-check %s refusal (%s); could not inspect the existing gate refusal artifact: %v", status, detail, statErr)
			}
			if !info.Mode().IsRegular() {
				return &PlanCheckRefusal{Path: final, Status: "malformed", Detail: "existing result artifact is not a regular file"}
			}
			existingErr := judgePlanCheckArtifact(ctx, env, final, plan, script, false)
			if existingErr != nil {
				return existingErr
			}
			digest, digestErr := fileSHA256(final)
			if digestErr != nil {
				return fmt.Errorf("plan-check %s refusal (%s); could not hash the existing result artifact: %v", status, detail, digestErr)
			}
			// A checker that guessed the final path cannot turn a gate-side
			// refusal into a pass by writing a valid result directly.
			return &PlanCheckRefusal{Path: final, SHA256: digest, Status: status, Detail: detail}
		}
		return fmt.Errorf("plan-check %s refusal (%s); could not install the gate refusal artifact: %v", status, detail, err)
	}
	digest, err := fileSHA256(final)
	if err != nil {
		return fmt.Errorf("plan-check %s refusal (%s); could not hash the installed gate refusal artifact: %v", status, detail, err)
	}
	refusal.Path = final
	refusal.SHA256 = digest
	return refusal
}

func boundPlanCheckGateDetail(detail string) string {
	if len(detail) <= planCheckGateDetailLimit {
		return detail
	}
	const suffix = "..."
	limit := planCheckGateDetailLimit - len(suffix)
	for limit > 0 && !utf8.RuneStart(detail[limit]) {
		limit--
	}
	return detail[:limit] + suffix
}

func reservePlanCheckTemp(directory string) (string, error) {
	file, err := os.CreateTemp(directory, ".plan-check-result-*.json")
	if err != nil {
		return "", err
	}
	name := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	if err := os.Remove(name); err != nil {
		return "", err
	}
	return name, nil
}

func judgePlanCheckArtifact(ctx context.Context, env Env, path, plan, script string, nonzero bool) error {
	digest, err := fileSHA256(path)
	if err != nil {
		return &PlanCheckRefusal{Path: path, Status: "malformed", Detail: fmt.Sprintf("result artifact is unreadable: %v", err)}
	}
	data, err := readPlanCheckResult(path)
	refuse := func(status, detail string) error {
		return &PlanCheckRefusal{Path: path, SHA256: digest, Status: status, Detail: detail}
	}
	if err != nil {
		return refuse("malformed", err.Error())
	}
	var result PlanCheckResult
	if err := json.Unmarshal(data, &result); err != nil {
		return refuse("malformed", fmt.Sprintf("result artifact is not valid plan-check.result.v1 JSON: %v", err))
	}
	findings := len(result.Findings)
	refuseResult := func(status, detail string) error {
		return &PlanCheckRefusal{Path: path, SHA256: digest, Findings: findings, Status: status, Detail: detail}
	}
	if result.Gate.Kind == planCheckGateRefusalKind {
		status := result.Status
		if status == "" {
			status = result.Gate.Status
		}
		if status == "" || status == "pass" {
			status = "malformed"
		}
		detail := result.Gate.Detail
		if detail == "" {
			detail = "the plan-check gate refusal artifact is authoritative and did not pass"
		}
		return &PlanCheckRefusal{Path: path, SHA256: digest, Findings: result.Counts.Total, Status: status, Detail: detail}
	}
	if err := validatePlanCheckShape(data, &result); err != nil {
		return refuseResult("malformed", err.Error())
	}
	if result.Version != 1 {
		return refuseResult(result.Status, fmt.Sprintf("result version is %d, not plan-check.result.v1", result.Version))
	}
	if result.PlanAccepted.Path != plan {
		return refuseResult(result.Status, "planAccepted.path does not name the run's final plan.accepted")
	}
	if digest, _ := fileSHA256(plan); digest != result.PlanAccepted.SHA256 {
		return refuseResult(result.Status, "planAccepted.sha256 is stale or does not match the final plan.accepted")
	}
	narrative, err := resolvePlanCheckNarrative(plan)
	if err != nil {
		return refuseResult(result.Status, err.Error())
	}
	if result.Narrative.Path != narrative {
		return refuseResult(result.Status, "narrative.path does not name the resolved plan narrative")
	}
	if digest, _ := fileSHA256(narrative); digest != result.Narrative.SHA256 {
		return refuseResult(result.Status, "narrative.sha256 is stale or does not match the resolved narrative")
	}
	if !samePlanCheckFile(result.Checker.Path, env.Cwd, script) {
		return refuseResult(result.Status, "checker.path does not resolve to utility-scripts/plan-check.sh")
	}
	if digest, _ := fileSHA256(script); digest != result.Checker.SHA256 {
		return refuseResult(result.Status, "checker.sha256 does not match utility-scripts/plan-check.sh")
	}
	headCommand := exec.CommandContext(ctx, "git", "-C", env.Cwd, "rev-parse", "HEAD")
	headOutput, err := headCommand.Output()
	if err != nil {
		return refuseResult(result.Status, fmt.Sprintf("could not resolve the worktree head: %v%s", err, commandDetail(err)))
	}
	if head := strings.TrimSpace(string(headOutput)); result.HeadCommit != head {
		return refuseResult(result.Status, fmt.Sprintf("headCommit is %q, not the current worktree head %q", result.HeadCommit, head))
	}
	if result.Cwd != env.Cwd {
		return refuseResult(result.Status, "cwd does not match the run working directory")
	}
	if result.Truncated {
		return refuseResult(result.Status, "truncated is true; a partial result cannot pass")
	}
	if result.Counts.Total != findings {
		return refuseResult(result.Status, fmt.Sprintf("counts.total is %d but the artifact holds %d findings", result.Counts.Total, findings))
	}
	switch result.Status {
	case "pass":
		if findings != 0 || result.Counts.Total != 0 {
			return refuseResult(result.Status, "status pass requires no findings and counts.total 0")
		}
		if nonzero {
			return refuseResult(result.Status, "a pass artifact contradicts the checker's nonzero exit")
		}
		return nil
	case "refuse", "unchecked", "error":
		return refuseResult(result.Status, "the plan-check result artifact is authoritative and did not pass")
	default:
		return refuseResult(result.Status, fmt.Sprintf("unsupported plan-check status %q", result.Status))
	}
}

func validatePlanCheckShape(data []byte, result *PlanCheckResult) error {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(data, &root); err != nil {
		return err
	}
	for _, name := range []string{"version", "status", "truncated", "findings", "counts", "planAccepted", "narrative", "checker", "headCommit", "cwd"} {
		if raw, ok := root[name]; !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("result artifact is missing required field %s", name)
		}
	}
	if result.Findings == nil {
		return fmt.Errorf("result artifact findings must be an array")
	}
	for name, value := range map[string]PlanCheckFile{
		"planAccepted": result.PlanAccepted, "narrative": result.Narrative, "checker": result.Checker,
	} {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(root[name], &fields); err != nil {
			return fmt.Errorf("result artifact field %s must be an object", name)
		}
		for _, field := range []string{"path", "sha256"} {
			if raw, ok := fields[field]; !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
				return fmt.Errorf("result artifact is missing required field %s.%s", name, field)
			}
		}
		if value.Path == "" || value.SHA256 == "" {
			return fmt.Errorf("result artifact %s path and sha256 must not be empty", name)
		}
	}
	var counts map[string]json.RawMessage
	if err := json.Unmarshal(root["counts"], &counts); err != nil {
		return fmt.Errorf("result artifact counts must be an object")
	}
	if raw, ok := counts["total"]; !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return fmt.Errorf("result artifact is missing required field counts.total")
	}
	if result.HeadCommit == "" || result.Cwd == "" || result.Status == "" {
		return fmt.Errorf("result artifact status, headCommit and cwd must not be empty")
	}
	return nil
}

func resolvePlanCheckNarrative(plan string) (string, error) {
	directory := filepath.Dir(plan)
	preferred := filepath.Join(directory, "plan.md")
	if info, err := os.Stat(preferred); err == nil && info.Mode().IsRegular() {
		return preferred, nil
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return "", fmt.Errorf("could not resolve the plan narrative: %v", err)
	}
	var matches []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "plan-") || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		info, err := entry.Info()
		if err == nil && info.Mode().IsRegular() {
			matches = append(matches, filepath.Join(directory, entry.Name()))
		}
	}
	if len(matches) != 1 {
		return "", fmt.Errorf("plan narrative is missing or ambiguous: need plan.md or exactly one plan-*.md beside plan.accepted")
	}
	return matches[0], nil
}

func samePlanCheckFile(recorded, cwd, script string) bool {
	if recorded == "" {
		return false
	}
	candidate := recorded
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(cwd, candidate)
	}
	candidateAbs, err1 := filepath.Abs(candidate)
	scriptAbs, err2 := filepath.Abs(script)
	if err1 != nil || err2 != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(candidateAbs); err == nil {
		candidateAbs = resolved
	}
	if resolved, err := filepath.EvalSymlinks(scriptAbs); err == nil {
		scriptAbs = resolved
	}
	return filepath.Clean(candidateAbs) == filepath.Clean(scriptAbs)
}

func readPlanCheckResult(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("result artifact cannot be opened: %v", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("result artifact is not a regular file")
	}
	if info.Size() > planCheckResultLimit {
		return nil, fmt.Errorf("result artifact is %d bytes; the plan-check.result.v1 limit is %d", info.Size(), planCheckResultLimit)
	}
	data, err := io.ReadAll(io.LimitReader(file, planCheckResultLimit+1))
	if err != nil {
		return nil, fmt.Errorf("result artifact cannot be read: %v", err)
	}
	if len(data) > planCheckResultLimit {
		return nil, fmt.Errorf("result artifact exceeds the %d-byte limit", planCheckResultLimit)
	}
	return data, nil
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
