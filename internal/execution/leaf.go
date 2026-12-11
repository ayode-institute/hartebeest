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
	"strconv"
	"strings"

	"github.com/ayode-institute/hartebeest/internal/registry"
)

// leafFile is where a run records the one leaf it writes into. It is written once,
// the first time the plan has declared its issue, and read back on resume: the leaf
// is an address, so a resumed run must land on the same one even if the selection
// artifact that produced it has since been rewritten.
const leafFile = "registry-leaf.json"

// leafRecordVersion is the record shape this run writes: project, issue, the
// canonical ref, and the leaf. A record of another version is refused rather
// than read as if it carried the canonical issue it predates.
const leafRecordVersion = 2

// leafRecord is that record. The project and issue are kept beside the leaf so the
// address can be re-derived and proved: a record that disagrees with the address
// function is the silent two-leaves failure the single implementation exists to
// prevent, and it must be a refusal rather than a file somebody happens to read.
type leafRecord struct {
	Version int    `json:"version"`
	Project string `json:"project"`
	Issue   int    `json:"issue"`
	Ref     string `json:"ref"`
	Leaf    string `json:"leaf"`
}

// recordedLeaf returns the leaf this run has already recorded, if any.
func recordedLeaf(runDir string) (leafRecord, bool, error) {
	raw, err := os.ReadFile(filepath.Join(runDir, leafFile))
	if errors.Is(err, os.ErrNotExist) {
		return leafRecord{}, false, nil
	}
	if err != nil {
		return leafRecord{}, false, fmt.Errorf("%w: the run's leaf record cannot be read: %v", ErrExecution, err)
	}
	var record leafRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return leafRecord{}, false, fmt.Errorf("%w: the run's leaf record is not readable JSON: %v", ErrExecution, err)
	}
	return record, true, nil
}

// resolveLeaf records the one leaf this run writes into, and the canonical issue
// address every row must name.
//
// It is computed here, once, from the issue selection the plan produced, and passed
// to every writer afterwards. A writer that computed its own address would be a
// second implementation of the same pure function, and two implementations disagree
// silently. Absence is not yet an error: before the plan has selected an issue there
// is nothing to address. A selection that names no issue, or a set of several that
// selects none, is a refusal — the plan's precondition, not a warning. A single
// named issue is addressed whether or not the dispatcher selected it: its abandon
// row belongs in that issue's leaf.
func resolveLeaf(planning planningRecord, runDir, instanceDir string) (string, string, error) {
	record, found, err := recordedLeaf(runDir)
	if err != nil {
		return "", "", err
	}
	if found {
		return leafTarget(planning, record)
	}
	if planning.RegistryRoot == "" {
		return "", "", nil
	}
	selectionPath := ""
	if instanceDir != "" {
		selectionPath = filepath.Join(instanceDir, "issue.selected.json")
	}
	if selectionPath == "" {
		// A stop recorded between a completed visit and the next launch has no
		// instance directory to carry a selection; the planning issue is the only
		// address the run has, exactly as it is before the dispatcher selects.
		return planningTarget(planning)
	}
	if _, err := os.Stat(selectionPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// Before the dispatcher writes the selection, the planning issue is
			// still the only address this run has. It is the leaf the planner's
			// own log was published into, so the first step can be addressed
			// instead of failing with "a run serves one issue".
			return planningTarget(planning)
		}
		return "", "", fmt.Errorf("%w: the issue selection %s cannot be read: %v", ErrExecution, selectionPath, err)
	}
	planningRepo, planningNumber := planningAddress(planning)
	selected, err := registry.ReadSelectionFor(selectionPath, planningRepo, planningNumber)
	if err != nil {
		return "", "", err
	}
	leaf, err := registry.Leaf(planning.RegistryRoot, selected.Project, selected.Number)
	if err != nil {
		return "", "", err
	}
	if err := registry.Ensure(leaf); err != nil {
		return "", "", err
	}
	encoded, err := json.Marshal(leafRecord{Version: leafRecordVersion, Project: selected.Project, Issue: selected.Number, Ref: selected.Ref(), Leaf: leaf})
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrExecution, err)
	}
	if err := os.WriteFile(filepath.Join(runDir, leafFile), append(encoded, '\n'), 0o600); err != nil {
		return "", "", fmt.Errorf("%w: the run's leaf record cannot be written: %v", ErrExecution, err)
	}
	// The address is persisted for the whole run: the repository, its URL, the
	// number and the ref, with the digest of the selection they were read from.
	// Later steps read one record instead of re-deriving an address from a path.
	if err := writeIssueRecord(runDir, selected, leaf, selectionPath); err != nil {
		return "", "", err
	}
	return leaf, selected.Ref(), nil
}

// writeIssueRecord persists the run's explicit address once the selection has
// been read, so no later step has to infer a repository from a directory.
func writeIssueRecord(runDir string, selected registry.SelectedIssue, leaf, selectionPath string) error {
	record := map[string]any{
		"version":       2,
		"repositoryUrl": selected.RepositoryURL,
		"repository":    selected.Repository,
		"project":       selected.Project,
		"issue":         selected.Number,
		"issueRef":      selected.Ref(),
		"leaf":          leaf,
		"selection":     selectionPath,
	}
	if body, err := os.ReadFile(selectionPath); err == nil {
		sum := sha256.Sum256(body)
		record["sha256"] = hex.EncodeToString(sum[:])
	}
	encoded, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: the run's issue record cannot be encoded: %v", ErrExecution, err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "issue.json"), append(encoded, '\n'), 0o600); err != nil {
		return fmt.Errorf("%w: the run's issue record cannot be written: %v", ErrExecution, err)
	}
	return nil
}

// planningAddress is the repository and number the route was planned for. The
// selection is made inside that run, so a selection that states the number but
// not the repository is answered by the planning issue rather than refused.
func planningAddress(planning planningRecord) (string, int) {
	ref := strings.TrimSpace(planning.IssueRef)
	at := strings.LastIndex(ref, "#")
	if at <= 0 {
		return "", 0
	}
	number, err := strconv.Atoi(strings.TrimSpace(ref[at+1:]))
	if err != nil {
		return "", 0
	}
	return strings.TrimSpace(ref[:at]), number
}

// planningTarget is the address a run has before its dispatcher selects an
// issue: the planning issue's leaf, proved against the address function. It is
// the leaf the planner's own log was published into, so the first step — and a
// stop that never reached a selection — can be addressed instead of failing
// with "a run serves one issue".
func planningTarget(planning planningRecord) (string, string, error) {
	if planning.RegistryLeaf == "" || planning.IssueRef == "" || planning.Project == "" || planning.Issue <= 0 {
		return "", "", nil
	}
	if err := registry.CheckRef(planning.IssueRef, planning.Project, planning.Issue); err != nil {
		return "", "", fmt.Errorf("%w: the planning issue and its leaf disagree: %v", ErrExecution, err)
	}
	expected, err := registry.Leaf(planning.RegistryRoot, planning.Project, planning.Issue)
	if err != nil || expected != planning.RegistryLeaf {
		return "", "", fmt.Errorf("%w: the planning leaf %s is not %s#%d's address", ErrExecution, planning.RegistryLeaf, planning.Project, planning.Issue)
	}
	return planning.RegistryLeaf, planning.IssueRef, nil
}

// completeLeafRecord writes the run's leaf record from the selection a completed
// visit left, when the resolution after that completion failed. Replay re-derives
// the walk from the same evidence, so a resume must complete the record before it
// reconciles @state or launches another step: without the record every later step
// falls back to the planning issue and the journal's rows have no address.
func completeLeafRecord(planning planningRecord, runDir string, entries []Entry) {
	if planning.RegistryRoot == "" {
		return
	}
	if _, found, err := recordedLeaf(runDir); err != nil || found {
		return
	}
	for _, entry := range entries {
		if entry.Outcome != "completed" || entry.InstanceRunDir == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(entry.InstanceRunDir, "issue.selected.json")); err != nil {
			continue
		}
		if _, _, err := resolveLeaf(planning, runDir, entry.InstanceRunDir); err != nil {
			warnState("leaf record: %v", err)
		}
		return
	}
}

// leafTarget validates a recorded leaf against the address function and the
// canonical issue. It is the read-only half of resolveLeaf, shared with the
// @state writer and the reconciler.
func leafTarget(planning planningRecord, record leafRecord) (string, string, error) {
	if record.Version != leafRecordVersion {
		return "", "", fmt.Errorf("%w: the run's leaf record version %d is not %d; it predates the canonical issue and must be re-recorded",
			ErrExecution, record.Version, leafRecordVersion)
	}
	expected, err := registry.Leaf(planning.RegistryRoot, record.Project, record.Issue)
	if err != nil {
		return "", "", err
	}
	if expected != record.Leaf {
		return "", "", fmt.Errorf("%w: the run's leaf record says %s but %s#%d addresses %s; the record and the address function disagree",
			ErrExecution, record.Leaf, record.Project, record.Issue, expected)
	}
	// The canonical issue is not derivable from the leaf: the owner lives in
	// the selection. A record written before the canonical form existed cannot
	// be attributed, and inventing an owner would be worse than refusing.
	if record.Ref == "" {
		return "", "", fmt.Errorf("%w: the run's leaf record names no canonical issue; the selection must be re-recorded", ErrExecution)
	}
	if err := registry.CheckRef(record.Ref, record.Project, record.Issue); err != nil {
		return "", "", fmt.Errorf("%w: the run's leaf record and its issue disagree: %v", ErrExecution, err)
	}
	return record.Leaf, record.Ref, nil
}

// recordedLeafTarget returns the leaf a run has already recorded. It never
// writes the record: status and reconciliation read what earlier steps wrote.
func recordedLeafTarget(runDir string, planning planningRecord) (string, string, bool, error) {
	if strings.TrimSpace(runDir) == "" {
		return "", "", false, nil
	}
	record, found, err := recordedLeaf(runDir)
	if err != nil || !found {
		return "", "", false, err
	}
	leaf, ref, err := leafTarget(planning, record)
	if err != nil {
		return "", "", false, err
	}
	return leaf, ref, true, nil
}
