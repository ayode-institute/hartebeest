// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package planner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Storage v2: the run's raw directory is <root>/<project>/<issue>/logs/<run-id>,
// the frozen inputs move under inputs/, and the plan and evidence mirrors exist
// beside it. The canonical configuration stays where it always was.
func TestPlanUnderStorageRootUsesTheIssueLayout(t *testing.T) {
	document := routeDocument(t, "../../examples/machine.json", "Resolve issue #8121 from repo")
	options := fixture(t, string(document))
	options.StorageRoot = t.TempDir()
	outcome, err := Plan(context.Background(), options)
	if err != nil || outcome.Route == nil {
		t.Fatalf("plan: %+v %v", outcome, err)
	}
	issueDir := filepath.Join(options.StorageRoot, "project", "1")
	runDir := filepath.Join(issueDir, "logs", filepath.Base(outcome.RunDir))
	if outcome.RunDir != runDir {
		t.Fatalf("run dir = %q, want %q", outcome.RunDir, runDir)
	}
	for _, name := range []string{"agents.authored.json", "agents.projection.json", "catalog.json", "machine.json", "prompt.txt", "planner.packet.json", "planning.prompt"} {
		path := filepath.Join(runDir, "inputs", name)
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("frozen input %s is missing: %v", path, err)
		}
	}
	runID := filepath.Base(runDir)
	for _, path := range []string{
		filepath.Join(issueDir, "plans", runID, "route.accepted.json"),
		filepath.Join(issueDir, "plans", runID, "planning.prompt"),
		filepath.Join(runDir, "route.accepted.json"),
		filepath.Join(issueDir, "state"),
		filepath.Join(runDir, "telemetry"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s is missing: %v", path, err)
		}
	}
	var record struct {
		StorageRoot string `json:"storageRoot"`
		IssueDir    string `json:"issueDir"`
		LogDir      string `json:"logDir"`
		PlanDir     string `json:"planDir"`
		EvidenceDir string `json:"evidenceDir"`
		StateDir    string `json:"stateDir"`
		Project     string `json:"project"`
		Issue       int    `json:"issue"`
	}
	raw, err := os.ReadFile(filepath.Join(runDir, "planning.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	if record.StorageRoot != options.StorageRoot || record.IssueDir != issueDir ||
		record.Project != "project" || record.Issue != 1 ||
		record.LogDir != runDir ||
		record.PlanDir != filepath.Join(issueDir, "plans", runID) ||
		record.EvidenceDir != filepath.Join(issueDir, "evidence", runID) ||
		record.StateDir != filepath.Join(issueDir, "state") {
		t.Fatalf("planning record does not carry the layout: %+v", record)
	}
	// The launch envelope names the storage root beside the legacy state root,
	// which now points into the run's own steps tree.
	launch, err := os.ReadFile(filepath.Join(runDir, "launch.json"))
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Options map[string]any `json:"options"`
	}
	if err := json.Unmarshal(launch, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Options["storage-root"] != options.StorageRoot ||
		envelope.Options["state-dir"] != filepath.Join(issueDir, "state") ||
		envelope.Options["log-dir"] != filepath.Join(runDir, "telemetry") {
		t.Fatalf("launch envelope = %v", envelope.Options)
	}
	if stateRoot, _ := envelope.Options["state-root"].(string); stateRoot != filepath.Join(runDir, "steps", "planning-1", "klipspringer") {
		t.Fatalf("state-root = %q", stateRoot)
	}
}

// A dotted repository keeps its canonical dots in the issue and only the leaf
// project is sanitized, which is the address rule the registry already states.
func TestPlanUnderStorageRootSanitizesTheLeafProject(t *testing.T) {
	document := routeDocument(t, "../../examples/machine.json", "Resolve issue #8121 from repo")
	options := fixture(t, string(document))
	options.StorageRoot = t.TempDir()
	options.IssueRef = "ayode-institute/codermerlin.academy-backend#4979"
	outcome, err := Plan(context.Background(), options)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	want := filepath.Join(options.StorageRoot, "codermerlin-academy-backend", "4979", "logs", filepath.Base(outcome.RunDir))
	if outcome.RunDir != want {
		t.Fatalf("run dir = %q, want %q", outcome.RunDir, want)
	}
}
