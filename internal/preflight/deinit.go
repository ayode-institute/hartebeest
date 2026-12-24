// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package preflight

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/ayode-institute/hartebeest/internal/lifecycle"
)

const deinitMarkerName = "preflight.deinit.json"

// Teardown runs top-level de-init once for a route that reached a terminal.
// The caller owns the terminal-only decision; this function owns authentication,
// locking, digest verification, process bounds and durable outcome records.
func Teardown(_ context.Context, summary Summary, recordBytes []byte, runDir string, options Options) (DeinitRecord, error) {
	options.Timeouts = normalizeTimeouts(options.Timeouts)
	if len(recordBytes) == 0 || len(recordBytes) > MaxPreparationRecordBytes {
		return DeinitRecord{Status: "failed", Rule: "P10"}, refuse("P10", "preparation record is empty or exceeds %d bytes", MaxPreparationRecordBytes)
	}
	if summary.RecordSHA256 != "" && digestBytes(recordBytes) != summary.RecordSHA256 {
		return DeinitRecord{Status: "failed", Rule: "P10"}, refuse("P10", "preparation record digest differs from the planning summary")
	}
	var frozen Record
	decoder := json.NewDecoder(bytes.NewReader(recordBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&frozen); err != nil {
		return DeinitRecord{Status: "failed", Rule: "P10"}, refuse("P10", "decode preparation record: %v", err)
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return DeinitRecord{Status: "failed", Rule: "P10"}, refuse("P10", "decode preparation record: %v", err)
	}
	if frozen.Version != 1 || frozen.Kind != "hartebeest.preflight" || frozen.Failure != nil {
		return DeinitRecord{Status: "failed", Rule: "P10"}, refuse("P10", "preparation record is not a successful version-1 preparation")
	}
	if err := crossCheck(summary, frozen); err != nil {
		return DeinitRecord{Status: "failed", Rule: "P10"}, err
	}

	// De-init deliberately never inherits the run context: terminal cleanup must
	// still run when the context that drove the visits has been canceled.
	ctx := context.Background()
	lock, err := acquireLock(ctx, frozen.Preparation.LockPath, options.Timeouts.Lock)
	if err != nil {
		return DeinitRecord{Status: "failed", Rule: RefusalRule(err)}, err
	}
	defer lock.Close()

	markerPath := filepath.Join(runDir, deinitMarkerName)
	if _, err := os.Lstat(markerPath); err == nil {
		previous := readDeinitMarker(markerPath)
		previous.Status = "skipped"
		previous.Rule = ""
		previous.Reason = "de-init marker already exists"
		return previous, nil
	} else if !os.IsNotExist(err) {
		return DeinitRecord{Status: "failed", Rule: "P10"}, refuse("P10", "inspect de-init marker: %v", err)
	}

	root, err := resolveWorktree(frozen.Worktree)
	if err != nil {
		return finishDeinit(frozen, markerPath, DeinitRecord{Status: "failed", Rule: "P2", Reason: err.Error()}, nil,
			refuse("P2", "resolve frozen worktree for de-init: %v", err), options)
	}
	frozenScript := findScript(frozen.Scripts, lifecycle.DeinitScript)
	script, scriptErr := verifyDeinitScript(root, frozenScript)
	if scriptErr != nil {
		return finishDeinit(frozen, markerPath, DeinitRecord{Status: "failed", Rule: "P2", ScriptSHA256: frozenScript.SHA256, Reason: scriptErr.Error()}, nil, scriptErr, options)
	}
	if script.Path == "" {
		return finishDeinit(frozen, markerPath, DeinitRecord{Status: "absent"}, nil, nil, options)
	}

	env := commandEnvironment(options, &lifecycle.Delta{}, "")
	env = mergeEnvironment(env, "HARTEBEEST_PREFLIGHT_LOCK="+frozen.Preparation.LockPath)
	result := lifecycle.Run(ctx, script, root, env, options.Timeouts.Deinit, options.Timeouts.Grace)
	command := commandRecord("deinit", []string{"bash", script.Path}, result)
	outcome := DeinitRecord{
		ScriptSHA256: frozenScript.SHA256,
		Status:       "completed",
		DurationMS:   result.Duration.Milliseconds(),
		Stdout:       result.Stdout,
		Stderr:       result.Stderr,
	}
	var teardownErr error
	if result.Err != nil {
		teardownErr = refuse("P9", "de-init.sh failed (status %d, timedOut=%t, canceled=%t): %v", result.Status, result.TimedOut, result.Canceled, result.Err)
		outcome.Status = "failed"
		outcome.Rule = "P9"
		outcome.Reason = teardownErr.Error()
	}
	return finishDeinit(frozen, markerPath, outcome, &command, teardownErr, options)
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("more than one JSON value")
		}
		return err
	}
	return nil
}

func findScript(scripts []ScriptRecord, name string) ScriptRecord {
	for _, script := range scripts {
		if script.Name == name {
			return script
		}
	}
	return ScriptRecord{Name: name}
}

func verifyDeinitScript(root string, frozen ScriptRecord) (lifecycle.Script, error) {
	path := filepath.Join(root, lifecycle.DeinitScript)
	if frozen.Path != "" && filepath.Clean(frozen.Path) != path {
		return lifecycle.Script{}, refuse("P2", "de-init.sh path differs from the frozen preparation")
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		if frozen.Present {
			return lifecycle.Script{}, refuse("P2", "de-init.sh presence differs from the frozen preparation")
		}
		return lifecycle.Script{}, nil
	}
	if err != nil {
		return lifecycle.Script{}, refuse("P2", "inspect de-init.sh: %v", err)
	}
	if !frozen.Present {
		return lifecycle.Script{}, refuse("P2", "de-init.sh presence differs from the frozen preparation")
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || !pathWithin(root, path) {
		return lifecycle.Script{}, refuse("P2", "de-init.sh is no longer a contained regular, non-symlink file")
	}
	if err := lifecycle.SourceExecutableCheck(path); err != nil {
		return lifecycle.Script{}, refuse("P2", "de-init.sh: %v", err)
	}
	digest, err := lifecycle.FileDigest(path)
	if err != nil {
		return lifecycle.Script{}, refuse("P2", "read de-init.sh: %v", err)
	}
	if digest != frozen.SHA256 {
		return lifecycle.Script{}, refuse("P2", "de-init.sh digest differs from the frozen preparation")
	}
	return lifecycle.Script{Name: lifecycle.DeinitScript, Path: path, SHA256: digest}, nil
}

func finishDeinit(frozen Record, markerPath string, outcome DeinitRecord, command *CommandRecord, teardownErr error, options Options) (DeinitRecord, error) {
	frozen.Deinit = outcome
	frozen.StartedAt = utcNow(options).Format(time.RFC3339)
	frozen.ElapsedMS = outcome.DurationMS
	frozen.Attempt = nextAttempt(frozen.Preparation.Root)
	frozen.Failure = nil
	if command != nil {
		frozen.Commands = append(frozen.Commands, *command)
	}
	if teardownErr != nil {
		frozen.Failure = &FailureRecord{Kind: "deinit", Rule: RefusalRule(teardownErr), Message: teardownErr.Error()}
	}

	var recordErr error
	encoded, err := marshalRecord(&frozen)
	if err != nil {
		recordErr = err
	} else if err := appendRecord(frozen.Preparation.Root, encoded); err != nil {
		recordErr = err
	}
	eventErr := appendEvent(frozen.Events.Path, "DEINIT", "de-init "+outcome.Status, markerPath, options)
	allErr := errors.Join(teardownErr, recordErr, eventErr)
	if allErr != nil && teardownErr == nil {
		outcome.Status = "failed"
		outcome.Rule = RefusalRule(allErr)
		outcome.Reason = allErr.Error()
	}
	if err := writeDeinitMarker(markerPath, outcome); err != nil {
		allErr = errors.Join(allErr, err)
	}
	return outcome, allErr
}

func readDeinitMarker(path string) DeinitRecord {
	data, err := os.ReadFile(path)
	if err != nil {
		return DeinitRecord{}
	}
	var record DeinitRecord
	if json.Unmarshal(data, &record) != nil {
		return DeinitRecord{}
	}
	return record
}

func writeDeinitMarker(path string, record DeinitRecord) error {
	encoded, err := json.Marshal(record)
	if err != nil {
		return refuse("P10", "encode de-init marker: %v", err)
	}
	encoded = append(encoded, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return refuse("P10", "create de-init marker directory: %v", err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".deinit-*")
	if err != nil {
		return refuse("P10", "create de-init marker: %v", err)
	}
	name := temporary.Name()
	defer os.Remove(name)
	if err := temporary.Chmod(0o600); err == nil {
		_, err = temporary.Write(encoded)
	}
	if syncErr := temporary.Sync(); err == nil {
		err = syncErr
	}
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return refuse("P10", "write de-init marker: %v", err)
	}
	if err := os.Rename(name, path); err != nil {
		return refuse("P10", "replace de-init marker: %v", err)
	}
	return nil
}
