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
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ayode-institute/hartebeest/internal/config"
	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/preflight"
)

// observedWorktreeHeadTransition turns one step's observed HEAD pair into the
// journaled transition, or refuses a move the state did not declare.
func observedWorktreeHeadTransition(stateName string, state machine.State, before, after string) (*WorktreeHeadRecord, error) {
	if before == "" || after == "" || before == after {
		return nil, nil
	}
	if !state.MayAdvanceHead {
		return nil, fmt.Errorf("%w: state %q changed worktree HEAD from %s to %s without declaring mayAdvanceHead",
			ErrExecution, stateName, before, after)
	}
	return &WorktreeHeadRecord{Before: before, After: after}, nil
}

// headTransitionFromJournal proves that the journal records a chain of
// completed state transitions taking the frozen preparation head to the
// current worktree head. Every link must belong to a state the machine declared
// mayAdvanceHead. A journaled head change with no declaration, or a current head
// with no chain from the frozen head, is not an accepted transition.
func headTransitionFromJournal(frozenHead, currentHead string, entries []Entry, m *machine.Machine) (string, bool) {
	if frozenHead == "" || currentHead == "" || frozenHead == currentHead {
		return "", false
	}
	cursor := currentHead
	source := ""
	for index := len(entries) - 1; index >= 0; index-- {
		entry := entries[index]
		if entry.WorktreeHead == nil {
			continue
		}
		if entry.Outcome != "completed" {
			return "", false
		}
		transition := entry.WorktreeHead
		if transition.Before == "" || transition.After == "" || transition.Before == transition.After {
			return "", false
		}
		state, ok := m.States[entry.State]
		if !ok || !state.MayAdvanceHead {
			return "", false
		}
		if transition.After != cursor {
			continue
		}
		source = fmt.Sprintf("state %q step %q", entry.State, entry.StepID)
		cursor = transition.Before
		if cursor == frozenHead {
			return source, true
		}
	}
	return "", false
}

// reconcilePreparationHead refreshes the frozen preparation record only when
// the current worktree HEAD is proven by the journal's chain of declared
// state transitions. Any unproven head change returns false so the ordinary
// preflight P3 refusal remains authoritative.
func reconcilePreparationHead(ctx context.Context, runDir string, planning *planningRecord, configuration *config.Config, m *machine.Machine, options Options, journal *Journal, now func() time.Time) (bool, error) {
	if planning.Preflight == nil {
		return false, nil
	}
	currentHead, err := preflight.Head(ctx, planning.Cwd)
	if err != nil {
		return false, fmt.Errorf("%w: worktree HEAD: %v", ErrExecution, err)
	}
	if currentHead == planning.Preflight.Head {
		return false, nil
	}
	source, accepted := headTransitionFromJournal(planning.Preflight.Head, currentHead, journal.Entries(), m)
	if !accepted {
		return false, nil
	}
	oldHead := planning.Preflight.Head
	oldSummary := *planning.Preflight
	preparationOptions := executionPreflightOptions(*planning, options, runDir)
	preparationOptions.MCPNames = append([]string(nil), configuration.MCPPermittedFor(planning.PlannerAgent)...)
	preparationOptions.MCPServers = map[string]preflight.MCPServer{}
	for name, server := range configuration.MCPServers() {
		preparationOptions.MCPServers[name] = preflight.MCPServer{Path: server.Path}
	}
	preparation, prepareErr := preflight.Prepare(ctx, preparationOptions)
	if prepareErr != nil {
		return false, fmt.Errorf("%w: refresh preparation at accepted worktree HEAD %s: %v", ErrExecution, currentHead, prepareErr)
	}
	if preparation == nil || len(preparation.Bytes) == 0 || preparation.Record.Failure != nil {
		return false, fmt.Errorf("%w: refresh preparation returned no accepted record", ErrExecution)
	}
	summary := preparation.Summary
	summary.RecordPath = oldSummary.RecordPath
	if summary.Head != currentHead {
		return false, fmt.Errorf("%w: refreshed preparation head %q does not match worktree HEAD %q", ErrExecution, summary.Head, currentHead)
	}
	planning.Preflight = &summary
	planning.preflightDelta = preparation.Delta
	if err := persistPreparationRefresh(runDir, *planning, preparation.Bytes, summary); err != nil {
		return false, err
	}
	if err := journal.Append(Entry{
		RunID:        planning.RunID,
		Outcome:      "preparation.refreshed",
		Reason:       fmt.Sprintf("worktree HEAD advanced %s -> %s by %s", oldHead, currentHead, source),
		WorktreeHead: &WorktreeHeadRecord{Before: oldHead, After: currentHead},
		At:           now().UTC().Format(time.RFC3339Nano),
	}); err != nil {
		return false, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	return true, nil
}

// persistPreparationRefresh rewrites the frozen preparation record, planning
// summary and input manifest hashes that described the old head. The write is
// bounded to run-relative paths: a tampered manifest cannot redirect it.
func persistPreparationRefresh(runDir string, planning planningRecord, preparationBytes []byte, summary preflight.Summary) error {
	recordPath := summary.RecordPath
	if strings.TrimSpace(recordPath) == "" || filepath.IsAbs(recordPath) {
		return fmt.Errorf("%w: preparation record path %q is not run-relative", ErrExecution, recordPath)
	}
	clean := filepath.Clean(recordPath)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%w: preparation record path escapes the run", ErrExecution)
	}
	if err := os.WriteFile(filepath.Join(runDir, clean), preparationBytes, 0o600); err != nil {
		return fmt.Errorf("%w: write refreshed preparation record: %v", ErrExecution, err)
	}
	encodedPlanning, err := json.MarshalIndent(planning, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: encode refreshed planning record: %v", ErrExecution, err)
	}
	encodedPlanning = append(encodedPlanning, '\n')
	if err := os.WriteFile(filepath.Join(runDir, "planning.json"), encodedPlanning, 0o600); err != nil {
		return fmt.Errorf("%w: write refreshed planning record: %v", ErrExecution, err)
	}
	inputsPath := filepath.Join(runDir, "inputs.json")
	raw, err := os.ReadFile(inputsPath)
	if err != nil {
		return fmt.Errorf("%w: read input manifest: %v", ErrExecution, err)
	}
	var data manifest
	if err := json.Unmarshal(raw, &data); err != nil {
		return fmt.Errorf("%w: decode input manifest: %v", ErrExecution, err)
	}
	prepDigest := digestBytesOf(preparationBytes)
	planDigest := digestBytesOf(encodedPlanning)
	foundPlanning := false
	for index := range data.Inputs {
		input := &data.Inputs[index]
		switch input.Name {
		case "preparation.json":
			input.SHA256 = prepDigest
			input.Bytes = int64(len(preparationBytes))
		case "planning.json":
			input.SHA256 = planDigest
			input.Bytes = int64(len(encodedPlanning))
			foundPlanning = true
			if path := inputPath(*input); path != "" && path != "planning.json" {
				target, pathErr := cleanRunRelative(runDir, path)
				if pathErr != nil {
					return pathErr
				}
				if err := os.WriteFile(target, encodedPlanning, 0o600); err != nil {
					return fmt.Errorf("%w: write frozen planning copy: %v", ErrExecution, err)
				}
			}
		}
	}
	if !foundPlanning {
		return fmt.Errorf("%w: input manifest records no planning.json", ErrExecution)
	}
	encodedManifest, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: encode input manifest: %v", ErrExecution, err)
	}
	if err := os.WriteFile(inputsPath, append(encodedManifest, '\n'), 0o600); err != nil {
		return fmt.Errorf("%w: write input manifest: %v", ErrExecution, err)
	}
	return nil
}

func cleanRunRelative(runDir, path string) (string, error) {
	if strings.TrimSpace(path) == "" || filepath.IsAbs(path) {
		return "", fmt.Errorf("%w: frozen input path %q is not run-relative", ErrExecution, path)
	}
	clean := filepath.Clean(path)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: frozen input path %q escapes the run", ErrExecution, path)
	}
	return filepath.Join(runDir, clean), nil
}

func digestBytesOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
