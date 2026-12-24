// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package lifecycle validates and runs the optional scripts in a role packet.
// Script output is reduced to digests and lengths as it streams; no output text
// is retained. The process that runs Hartebeest is never changed.
package lifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	EnvironmentScript = "environment.sh"
	InitScript        = "init.sh"
	DeinitScript      = "de-init.sh"
)

// ScriptNames is the lifecycle order for discovery and display.
var ScriptNames = []string{EnvironmentScript, InitScript, DeinitScript}

// Timeouts bounds each kind of script and the graceful process-group stop.
type Timeouts struct {
	Environment time.Duration
	Init        time.Duration
	Deinit      time.Duration
	Grace       time.Duration
}

// DefaultTimeouts are the per-script bounds used by execution.
var DefaultTimeouts = Timeouts{
	Environment: 2 * time.Minute,
	Init:        10 * time.Minute,
	Deinit:      2 * time.Minute,
	Grace:       5 * time.Second,
}

// Script is one validated packet file.
type Script struct {
	Name   string `json:"name"`
	Path   string `json:"-"`
	SHA256 string `json:"sha256"`
}

// Output is the complete, non-textual record of one output stream.
type Output struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// Result records a script invocation without retaining its output.
type Result struct {
	Script   Script
	Status   int
	TimedOut bool
	Canceled bool
	Duration time.Duration
	Stdout   Output
	Stderr   Output
	Err      error
}

// Value names one changed value by digest. The value itself is not journaled.
type Value struct {
	Name         string `json:"name"`
	SHA256       string `json:"sha256,omitempty"`
	BeforeSHA256 string `json:"beforeSha256,omitempty"`
	// Bytes is process-local evidence for the top-level preparation record. It
	// is deliberately excluded from #115's role-hook journal representation.
	Bytes int64 `json:"-"`
}

// Delta is the exported difference between the before and after environments.
// values is process-local: the renderers need values, while journal conversion
// uses only the name-and-digest slices above.
type Delta struct {
	Added   []Value  `json:"added,omitempty"`
	Changed []Value  `json:"changed,omitempty"`
	Unset   []Value  `json:"unset,omitempty"`
	Refused []string `json:"refused,omitempty"`

	values map[string]string
}

// PacketDigests is implemented by packet.Packet.
type PacketDigests interface {
	Digest(string) (string, bool)
}

// Discover validates the scripts beside role.md. Absent scripts are no-ops.
func Discover(dir string, declared PacketDigests) (map[string]Script, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	scripts := make(map[string]Script)
	for _, name := range ScriptNames {
		path := filepath.Join(root, name)
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("lifecycle %s: %w", name, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("lifecycle %s must be a regular file, not a symlink", name)
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, fmt.Errorf("lifecycle %s: %w", name, err)
		}
		rel, err := filepath.Rel(root, resolved)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("lifecycle %s resolves outside the packet", name)
		}
		want, ok := declared.Digest(name)
		if !ok {
			return nil, fmt.Errorf("lifecycle %s is not declared by the packet manifest", name)
		}
		digest, err := FileDigest(path)
		if err != nil {
			return nil, fmt.Errorf("lifecycle %s: %w", name, err)
		}
		if !strings.EqualFold(want, digest) {
			return nil, fmt.Errorf("lifecycle %s digest differs from the packet manifest", name)
		}
		scripts[name] = Script{Name: name, Path: path, SHA256: digest}
	}
	return scripts, nil
}

// ValidateSyntax applies the same bounded bash syntax check used by hc.
func ValidateSyntax(ctx context.Context, script Script, timeout time.Duration) Result {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	result := Exec(ctx, []string{"bash", "-n", script.Path}, "", nil, timeout, DefaultTimeouts.Grace)
	result.Script = script
	return result
}

// FileDigest returns the SHA-256 of one readable file.
func FileDigest(path string) (string, error) {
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

func fileDigest(path string) (string, error) { return FileDigest(path) }

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// IsScript reports whether name is one of the three packet lifecycle files.
func IsScript(name string) bool {
	return name == EnvironmentScript || name == InitScript || name == DeinitScript
}

// SourceExecutableCheck gives hc the compile-only mode rule.
func SourceExecutableCheck(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("must be a regular file, not a symlink")
	}
	if info.Mode().Perm()&0o444 == 0 {
		return fmt.Errorf("must be readable")
	}
	if filepath.Base(path) != EnvironmentScript && info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("must be executable")
	}
	return nil
}
