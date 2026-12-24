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
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/router"
)

const planCheckJournalLimit = 8 << 20

// planCheckRecordForEdge maps a successful structured gate to its journal
// reference. A repository without a checker remains a no-op; a checker that ran
// must leave a readable pass artifact or the claimed completion fails closed.
func planCheckRecordForEdge(edge machine.Edge, cwd, instanceDir string) (*PlanCheckRecord, error) {
	declared := false
	for _, requirement := range edge.Requires {
		if requirement.Check == "plan-check" {
			declared = true
			break
		}
	}
	if !declared {
		return nil, nil
	}
	path, err := filepath.Abs(filepath.Join(instanceDir, "plan-check.result.json"))
	if err != nil {
		return nil, fmt.Errorf("resolve the passed plan-check artifact: %w", err)
	}
	info, artifactErr := os.Stat(path)
	if os.IsNotExist(artifactErr) {
		script := filepath.Join(cwd, "utility-scripts", "plan-check.sh")
		scriptInfo, scriptErr := os.Lstat(script)
		if os.IsNotExist(scriptErr) {
			return nil, nil
		}
		if scriptErr != nil {
			return nil, fmt.Errorf("inspect the passed plan-check gate checker: %w", scriptErr)
		}
		if !scriptInfo.Mode().IsRegular() {
			return nil, fmt.Errorf("the passed plan-check gate checker at %s has mode %s; only a truly absent checker is a no-op", script, scriptInfo.Mode())
		}
	}
	if artifactErr != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("the passed plan-check gate has no readable result artifact at %s", path)
	}
	if info.Size() > planCheckJournalLimit {
		return nil, fmt.Errorf("the passed plan-check artifact exceeds %d bytes", planCheckJournalLimit)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read the passed plan-check artifact: %w", err)
	}
	var result struct {
		Status   string            `json:"status"`
		Findings []json.RawMessage `json:"findings"`
	}
	if err := json.Unmarshal(data, &result); err != nil || result.Status != "pass" {
		return nil, fmt.Errorf("the passed plan-check artifact is not a readable pass result")
	}
	digest := sha256.Sum256(data)
	return &PlanCheckRecord{Artifact: path, SHA256: hex.EncodeToString(digest[:]), Findings: len(result.Findings), Status: result.Status}, nil
}

// planCheckRecordForRefusal preserves the typed gate reference through the
// router and stop wrappers, including gate-generated compatibility refusals.
func planCheckRecordForRefusal(cause error) *PlanCheckRecord {
	var refusal *router.PlanCheckRefusal
	if !errors.As(cause, &refusal) || refusal.Path == "" {
		return nil
	}
	return &PlanCheckRecord{Artifact: refusal.Path, SHA256: refusal.SHA256, Findings: refusal.Findings, Status: refusal.Status}
}
