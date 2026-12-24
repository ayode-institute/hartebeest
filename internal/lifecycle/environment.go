// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package lifecycle

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const sourceWrapper = `set -e; env -0 > "$HARTEBEEST_LIFECYCLE_BEFORE"; . "$HARTEBEEST_LIFECYCLE_SCRIPT"; env -0 > "$HARTEBEEST_LIFECYCLE_AFTER"`

var reservedPrefixes = []string{"KLIP_", "KUDU_", "SASSABY_", "HARTEBEEST_"}

// Source captures the exported environment delta in a controlled Bash shell.
// harnessNames are operator- or harness-owned names that a packet cannot alter.
func Source(ctx context.Context, script Script, workDir, instanceDir string, harnessNames []string, timeouts Timeouts) (Result, *Delta) {
	scratch := filepath.Join(instanceDir, "lifecycle")
	_ = os.RemoveAll(scratch)
	defer os.RemoveAll(scratch)
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		return failedSource(script, fmt.Errorf("create lifecycle capture directory: %w", err)), nil
	}
	if syntax := ValidateSyntax(ctx, script, timeouts.Environment); syntax.Err != nil || syntax.TimedOut || syntax.Canceled {
		return syntax, nil
	}
	timeout := timeouts.Environment
	if timeout <= 0 {
		timeout = DefaultTimeouts.Environment
	}
	grace := timeouts.Grace
	if grace <= 0 {
		grace = DefaultTimeouts.Grace
	}
	beforePath := filepath.Join(scratch, "before.env")
	afterPath := filepath.Join(scratch, "after.env")
	env := append([]string(nil), os.Environ()...)
	env = append(env,
		"HARTEBEEST_LIFECYCLE_BEFORE="+beforePath,
		"HARTEBEEST_LIFECYCLE_AFTER="+afterPath,
		"HARTEBEEST_LIFECYCLE_SCRIPT="+script.Path,
	)
	result := Exec(ctx, []string{"bash", "--noprofile", "--norc", "-c", sourceWrapper}, workDir, env, timeout, grace)
	result.Script = script
	after, afterErr := os.ReadFile(afterPath)
	if afterErr != nil {
		if result.Err == nil {
			result.Status = 0
		}
		result.Err = fmt.Errorf("sourced script ended the shell before the after-capture (exit, exec, or a failing command under set -e): %w", afterErr)
		return result, nil
	}
	before, beforeErr := os.ReadFile(beforePath)
	if beforeErr != nil {
		result.Err = fmt.Errorf("read lifecycle before-capture: %w", beforeErr)
		return result, nil
	}
	if result.Err != nil {
		return result, nil
	}
	beforeValues := parseEnv(before)
	afterValues := parseEnv(after)
	delta := &Delta{values: map[string]string{}}
	refused := map[string]bool{}
	for _, name := range harnessNames {
		refused[name] = true
	}
	allowed := func(name string) bool {
		if refused[name] {
			delta.Refused = append(delta.Refused, name)
			return false
		}
		for _, prefix := range reservedPrefixes {
			if strings.HasPrefix(name, prefix) {
				delta.Refused = append(delta.Refused, name)
				return false
			}
		}
		return true
	}
	for name, value := range afterValues {
		beforeValue, existed := beforeValues[name]
		if !existed {
			if allowed(name) {
				delta.Added = append(delta.Added, Value{Name: name, SHA256: digest(value), Bytes: int64(len(value))})
				delta.values[name] = value
			}
		} else if beforeValue != value {
			if allowed(name) {
				delta.Changed = append(delta.Changed, Value{Name: name, SHA256: digest(value), BeforeSHA256: digest(beforeValue), Bytes: int64(len(value))})
				delta.values[name] = value
			}
		}
	}
	for name, value := range beforeValues {
		if _, exists := afterValues[name]; !exists && allowed(name) {
			delta.Unset = append(delta.Unset, Value{Name: name, BeforeSHA256: digest(value), Bytes: 0})
		}
	}
	sortValues(delta.Added)
	sortValues(delta.Changed)
	sortValues(delta.Unset)
	sort.Strings(delta.Refused)
	delta.Refused = uniqueStrings(delta.Refused)
	return result, delta
}

func failedSource(script Script, err error) Result {
	result := Result{Script: script, Status: -1, Err: err}
	result.Stdout = newStreamDigest().record()
	result.Stderr = newStreamDigest().record()
	return result
}

func parseEnv(data []byte) map[string]string {
	values := map[string]string{}
	for _, record := range bytes.Split(data, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		parts := bytes.SplitN(record, []byte{'='}, 2)
		if len(parts) == 2 {
			values[string(parts[0])] = string(parts[1])
		}
	}
	return values
}

func sortValues(values []Value) {
	sort.Slice(values, func(i, j int) bool { return values[i].Name < values[j].Name })
}

func uniqueStrings(values []string) []string {
	if len(values) < 2 {
		return values
	}
	out := values[:1]
	for _, value := range values[1:] {
		if value != out[len(out)-1] {
			out = append(out, value)
		}
	}
	return out
}

// Overrides renders added and changed values for klipspringer.Options.Env.
func (d *Delta) Overrides() []string {
	if d == nil {
		return nil
	}
	values := append(append([]Value(nil), d.Added...), d.Changed...)
	sortValues(values)
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, value.Name+"="+d.values[value.Name])
	}
	return out
}

// UnsetNames renders unset names for klipspringer.Options.Unset.
func (d *Delta) UnsetNames() []string {
	if d == nil {
		return nil
	}
	out := make([]string, 0, len(d.Unset))
	for _, value := range d.Unset {
		out = append(out, value.Name)
	}
	return out
}

// ChildEnvironment appends the delta to the operator policy in runtimeconfig's
// NAME=mode:value representation.
func (d *Delta) ChildEnvironment(operator []string) []string {
	out := append([]string(nil), operator...)
	for _, assignment := range d.Overrides() {
		name, value, _ := strings.Cut(assignment, "=")
		out = append(out, name+"=replace:"+value)
	}
	for _, name := range d.UnsetNames() {
		out = append(out, name+"=unset")
	}
	return out
}

// ScriptEnvironment renders the complete environment for init.sh and de-init.sh.
// Harness declarations are not added to these script environments.
func (d *Delta) ScriptEnvironment(base []string) []string {
	if d == nil {
		return append([]string(nil), base...)
	}
	unset := map[string]bool{}
	for _, name := range d.UnsetNames() {
		unset[name] = true
	}
	out := make([]string, 0, len(base)+len(d.values))
	for _, entry := range base {
		name, _, _ := strings.Cut(entry, "=")
		_, replaced := d.values[name]
		if !unset[name] && !replaced {
			out = append(out, entry)
		}
	}
	return append(out, d.Overrides()...)
}
