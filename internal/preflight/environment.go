// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package preflight

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ayode-institute/hartebeest/internal/lifecycle"
)

func captureEnvironment(ctx context.Context, script lifecycle.Script, worktree, runDir string, harnessNames []string, options Options) (EnvironmentRecord, *lifecycle.Delta, error) {
	record := EnvironmentRecord{BeforeSHA256: digestBytes([]byte(strings.Join(os.Environ(), "\x00"))), HarnessNames: append([]string(nil), harnessNames...)}
	sort.Strings(record.HarnessNames)
	if script.Path == "" {
		delta := &lifecycle.Delta{}
		record.DeltaSHA256 = environmentDeltaDigest(record)
		return record, delta, nil
	}
	if runDir == "" {
		runDir = filepath.Join(options.StateRoot, "preflight-capture", options.RunID)
	}
	result, delta := lifecycle.Source(ctx, script, worktree, runDir, harnessNames, lifecycle.Timeouts{Environment: options.Timeouts.Environment, Init: options.Timeouts.Init, Deinit: options.Timeouts.Deinit, Grace: options.Timeouts.Grace})
	if result.Err != nil || delta == nil {
		return record, nil, refuse("P2", "source environment.sh (status %d, timedOut=%t, canceled=%t): %v", result.Status, result.TimedOut, result.Canceled, result.Err)
	}
	record.Added = environmentValues(delta.Added)
	record.Changed = environmentValues(delta.Changed)
	record.Unset = environmentValues(delta.Unset)
	record.Refused = append([]string(nil), delta.Refused...)
	record.DeltaSHA256 = environmentDeltaDigest(record)
	return record, delta, nil
}

func environmentValues(values []lifecycle.Value) []EnvironmentValue {
	out := make([]EnvironmentValue, 0, len(values))
	for _, value := range values {
		out = append(out, EnvironmentValue{Name: value.Name, SHA256: value.SHA256, BeforeSHA256: value.BeforeSHA256, Bytes: value.Bytes})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

type environmentIdentity struct {
	Name         string `json:"name"`
	SHA256       string `json:"sha256,omitempty"`
	BeforeSHA256 string `json:"beforeSha256,omitempty"`
}

func environmentDeltaDigest(record EnvironmentRecord) string {
	values := []environmentIdentity{}
	for _, group := range [][]EnvironmentValue{record.Added, record.Changed, record.Unset} {
		for _, value := range group {
			values = append(values, environmentIdentity{Name: value.Name, SHA256: value.SHA256, BeforeSHA256: value.BeforeSHA256})
		}
	}
	sort.Slice(values, func(i, j int) bool { return values[i].Name < values[j].Name })
	return digestJSON(values)
}

func environmentNames(record EnvironmentRecord) []string {
	set := map[string]bool{}
	for _, group := range [][]EnvironmentValue{record.Added, record.Changed, record.Unset} {
		for _, value := range group {
			set[value.Name] = true
		}
	}
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func sameEnvironmentNames(frozen, current EnvironmentRecord) bool {
	left, right := environmentNames(frozen), environmentNames(current)
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
