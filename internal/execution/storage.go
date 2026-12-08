// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ayode-institute/hartebeest/internal/storage"
)

// runStorage is one run's resolved storage-v2 directories. The run tree stays
// authoritative; the plan and evidence directories are mirrors readers use.
type runStorage struct {
	paths storage.Paths
}

// resolveRunStorage returns the run's storage geometry. The planning receipt
// froze it; a receipt that predates storage v2 can still be run against an
// explicit --storage-root, and its directories are derived from the run's
// recorded leaf.
func resolveRunStorage(planning planningRecord, runDir, override string) (*runStorage, error) {
	if strings.TrimSpace(override) != "" && !filepath.IsAbs(override) {
		return nil, fmt.Errorf("%w: --storage-root must be an absolute path", ErrExecution)
	}
	if strings.TrimSpace(planning.StorageRoot) == "" && strings.TrimSpace(override) == "" {
		return nil, nil
	}
	if strings.TrimSpace(planning.StorageRoot) != "" {
		if strings.TrimSpace(override) != "" && filepath.Clean(override) != filepath.Clean(planning.StorageRoot) {
			return nil, fmt.Errorf("%w: the run was planned under storage root %s, not %s", ErrExecution, planning.StorageRoot, override)
		}
		if strings.TrimSpace(planning.IssueDir) == "" {
			return nil, fmt.Errorf("%w: the planning receipt names a storage root without an issue directory", ErrExecution)
		}
		for name, path := range map[string]string{
			"issue-dir": planning.IssueDir, "plan-dir": planning.PlanDir,
			"evidence-dir": planning.EvidenceDir, "state-dir": planning.StateDir,
		} {
			if path != "" && !filepath.IsAbs(path) {
				return nil, fmt.Errorf("%w: the planning receipt's %s is not absolute: %q", ErrExecution, name, path)
			}
		}
		paths := storage.PathsFromRecord(planning.StorageRoot, planning.IssueDir, planning.LogDir, planning.PlanDir, planning.EvidenceDir, planning.StateDir, planning.RunID)
		// The raw directory follows the run that is actually executing: a moved
		// run must not write telemetry into a directory it left behind.
		paths.LogDir = runDir
		return &runStorage{paths: paths}, nil
	}
	record, found, err := recordedLeaf(runDir)
	if err != nil {
		return nil, err
	}
	if !found {
		// An old run that has selected no issue has no project to derive from;
		// the flag has nothing to address yet.
		return nil, nil
	}
	if _, _, err := leafTarget(planning, record); err != nil {
		return nil, err
	}
	layout, err := storage.Derive(override, record.Project, record.Issue)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	paths := layout.Paths(planning.RunID)
	paths.LogDir = runDir
	return &runStorage{paths: paths}, nil
}

func (s *runStorage) enabled() bool { return s != nil }

// ensure creates the mirror directories and the telemetry directory. A failure
// is a refusal: the operator asked for storage v2, and a run that cannot write
// where it was told is not the run that was requested.
func (s *runStorage) ensure() error {
	if !s.enabled() {
		return nil
	}
	if err := s.paths.Ensure(); err != nil {
		return fmt.Errorf("%w: %v", ErrExecution, err)
	}
	return nil
}

func (s *runStorage) telemetryDir() string {
	if !s.enabled() {
		return ""
	}
	return filepath.Join(s.paths.LogDir, "telemetry")
}

// mirrorPlan copies the accepted route into plans/<run-id>. A run planned before
// storage v2 is backfilled when it is first resumed against a storage root.
func (s *runStorage) mirrorPlan(runDir string) {
	if !s.enabled() {
		return
	}
	mirrorRunDocument(filepath.Join(runDir, "route.accepted.json"), filepath.Join(s.paths.PlanDir, "route.accepted.json"))
	mirrorRunDocument(filepath.Join(runDir, "planning.json"), filepath.Join(s.paths.PlanDir, "planning.json"))
}

// recordStep copies one visit's evidence into evidence/<run-id>/<step>. The
// journal already binds the digests; this mirror is for readers and is never
// allowed to fail the route.
func (s *runStorage) recordStep(stepID string, records []EvidenceRecord) {
	if !s.enabled() || len(records) == 0 {
		return
	}
	directory := filepath.Join(s.paths.EvidenceDir, stepID)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		warnState("evidence mirror %s: %v", stepID, err)
		return
	}
	for _, record := range records {
		name := filepath.Base(record.Name)
		if name == "" || name == "." || name == string(filepath.Separator) {
			name = filepath.Base(record.Artifact)
		}
		mirrorRunDocument(record.Artifact, filepath.Join(directory, name))
	}
	encoded, err := json.MarshalIndent(map[string]any{"v": 1, "step": stepID, "evidence": records}, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(directory, "evidence.json"), append(encoded, '\n'), 0o600)
}

// Verdict is the mirror of a run's final result. It is evidence, not authority:
// the local journal and @state carry the transition history.
type Verdict struct {
	V        int      `json:"v"`
	TS       string   `json:"ts"`
	Issue    string   `json:"issue,omitempty"`
	Run      string   `json:"run"`
	Host     string   `json:"host"`
	Terminal bool     `json:"terminal"`
	State    string   `json:"state"`
	Step     string   `json:"step,omitempty"`
	Agent    string   `json:"agent,omitempty"`
	Outcome  string   `json:"outcome"`
	Decision string   `json:"decision,omitempty"`
	Reason   string   `json:"reason,omitempty"`
	Evidence []string `json:"evidence"`
}

func (s *runStorage) writeVerdict(verdict Verdict) {
	if !s.enabled() {
		return
	}
	if verdict.V == 0 {
		verdict.V = 1
	}
	if verdict.TS == "" {
		verdict.TS = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if verdict.Host == "" {
		verdict.Host = hostName()
	}
	if verdict.Evidence == nil {
		verdict.Evidence = []string{}
	}
	encoded, err := json.MarshalIndent(verdict, "", "  ")
	if err != nil {
		return
	}
	mirrorBytes(filepath.Join(s.paths.EvidenceDir, "verdict.json"), append(encoded, '\n'))
}

// mirrorRunDocument copies one file into the storage tree. The copy is
// best-effort by design: a mirror failure must not discard a committed step.
func mirrorRunDocument(source, destination string) {
	body, err := readBounded(source, 1<<30)
	if err != nil {
		return
	}
	mirrorBytes(destination, body)
}

func mirrorBytes(destination string, body []byte) {
	if destination == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return
	}
	temporary := destination + ".tmp"
	if err := os.WriteFile(temporary, body, 0o600); err != nil {
		return
	}
	if err := os.Rename(temporary, destination); err != nil {
		_ = os.Remove(temporary)
	}
}
