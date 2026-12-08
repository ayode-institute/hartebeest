// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package storage owns the storage-v2 directory geometry for one issue.
//
// The layout is a constant of the cross-repository contract:
//
//	<root>/<project>/<issue>/
//	  logs/<run-id>/      raw journals, payloads, telemetry, console
//	  plans/<run-id>/     plan, session, route and handoff documents
//	  evidence/<run-id>/  verdicts, validation logs, diffs, attachments
//	  state/              ready/launch/config, liveness.json, supervision.json
//
// <project> is the leaf project name the registry address already sanitizes
// (dots become hyphens), and <issue> is the decimal issue number. Canonical
// configuration stays in the repository/worktree; the run freezes the exact
// inputs it used beneath logs/<run-id>/inputs/.
package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ayode-institute/hartebeest/internal/registry"
)

// ErrStorage classifies every storage-layout refusal.
var ErrStorage = errors.New("storage refused")

// Layout is one issue's storage geometry. Every directory is absolute.
type Layout struct {
	Root     string
	Project  string
	Issue    int
	IssueDir string
	LogsDir  string
	PlansDir string
	// EvidenceDir is the issue's evidence root; a run's evidence lives in
	// <EvidenceDir>/<run-id>.
	EvidenceDir string
	StateDir    string
}

// Paths is one run's resolved directories.
type Paths struct {
	Root        string
	IssueDir    string
	LogDir      string
	PlanDir     string
	EvidenceDir string
	StateDir    string
}

// Derive validates the storage root and the issue address and returns the issue
// layout without creating anything.
func Derive(root, repository string, number int) (Layout, error) {
	if strings.TrimSpace(root) == "" {
		return Layout{}, fmt.Errorf("%w: a storage root is required", ErrStorage)
	}
	if !filepath.IsAbs(root) {
		return Layout{}, fmt.Errorf("%w: the storage root must be absolute: %q", ErrStorage, root)
	}
	project, err := registry.ProjectName(repository)
	if err != nil {
		return Layout{}, fmt.Errorf("%w: %v", ErrStorage, err)
	}
	// The address function is the only validator of the number's range.
	if _, err := registry.Address(project, number); err != nil {
		return Layout{}, fmt.Errorf("%w: %v", ErrStorage, err)
	}
	clean := filepath.Clean(root)
	issueDir := filepath.Join(clean, project, strconv.Itoa(number))
	return Layout{
		Root:        clean,
		Project:     project,
		Issue:       number,
		IssueDir:    issueDir,
		LogsDir:     filepath.Join(issueDir, "logs"),
		PlansDir:    filepath.Join(issueDir, "plans"),
		EvidenceDir: filepath.Join(issueDir, "evidence"),
		StateDir:    filepath.Join(issueDir, "state"),
	}, nil
}

// RunDir is one run's raw directory: <logs>/<run-id>.
func (l Layout) RunDir(runID string) string {
	return filepath.Join(l.LogsDir, runID)
}

// PlanDir is one run's plan directory: <plans>/<run-id>.
func (l Layout) PlanDir(runID string) string {
	return filepath.Join(l.PlansDir, runID)
}

// EvidenceDirFor is one run's evidence directory: <evidence>/<run-id>.
func (l Layout) EvidenceDirFor(runID string) string {
	return filepath.Join(l.EvidenceDir, runID)
}

// Paths returns the concrete directories one run of this issue uses.
func (l Layout) Paths(runID string) Paths {
	return Paths{
		Root:        l.Root,
		IssueDir:    l.IssueDir,
		LogDir:      l.RunDir(runID),
		PlanDir:     l.PlanDir(runID),
		EvidenceDir: l.EvidenceDirFor(runID),
		StateDir:    l.StateDir,
	}
}

// Ensure creates the issue's durable directories. It is idempotent: two runners
// for one issue both succeed and neither truncates the other.
func (l Layout) Ensure() error {
	for _, directory := range []string{l.LogsDir, l.PlansDir, l.EvidenceDir, l.StateDir} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return fmt.Errorf("%w: %s cannot be created: %v", ErrStorage, directory, err)
		}
	}
	return nil
}

// Ensure creates the run's plan, evidence, state and telemetry directories.
// The raw run directory itself is created by the run allocator.
func (p Paths) Ensure() error {
	for _, directory := range []string{
		filepath.Join(p.LogDir, "telemetry"), p.PlanDir, p.EvidenceDir, p.StateDir,
	} {
		if directory == "" {
			continue
		}
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return fmt.Errorf("%w: %s cannot be created: %v", ErrStorage, directory, err)
		}
	}
	return nil
}

// PathsFromRecord reconstructs a run's paths from a planning receipt. Empty
// per-run fields are derived from the issue directory and the run id, so a
// receipt from an older planner still lands on the contract's geometry.
func PathsFromRecord(root, issueDir, logDir, planDir, evidenceDir, stateDir, runID string) Paths {
	paths := Paths{
		Root: root, IssueDir: issueDir, LogDir: logDir,
		PlanDir: planDir, EvidenceDir: evidenceDir, StateDir: stateDir,
	}
	if paths.LogDir == "" && paths.IssueDir != "" {
		paths.LogDir = filepath.Join(paths.IssueDir, "logs", runID)
	}
	if paths.PlanDir == "" && paths.IssueDir != "" {
		paths.PlanDir = filepath.Join(paths.IssueDir, "plans", runID)
	}
	if paths.EvidenceDir == "" && paths.IssueDir != "" {
		paths.EvidenceDir = filepath.Join(paths.IssueDir, "evidence", runID)
	}
	if paths.StateDir == "" && paths.IssueDir != "" {
		paths.StateDir = filepath.Join(paths.IssueDir, "state")
	}
	return paths
}
