// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package catalog

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tree lays down two roles, one with skills, plus an operation catalog that
// describes who owns what and who may call it.
func tree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, role := range []string{"orchestrator", "implementer"} {
		if err := os.MkdirAll(filepath.Join(root, role), 0o755); err != nil {
			t.Fatal(err)
		}
		text := "# " + role + "\n\n**Mission:** Responsibility of " + role + ".\n"
		if err := os.WriteFile(filepath.Join(root, role, RoleFile), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, file := range ContractFiles {
			body := "# " + strings.TrimSuffix(file, ".md") + "\n\n- condition for " + role + "\n"
			if err := os.WriteFile(filepath.Join(root, role, file), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, skill := range []string{"worktree-sweep", "session-notes-update"} {
		if err := os.MkdirAll(filepath.Join(root, "orchestrator", SkillsDir, skill), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "implementer", SkillsDir, "api-implement"), 0o755); err != nil {
		t.Fatal(err)
	}
	tooling := `{
  "schemaVersion": 1,
  "entries": [
    {"operation": "run-implementation", "targetRole": "implementer", "allowedCallerRoles": ["orchestrator"]},
    {"operation": "run-plan", "targetRole": "planner", "allowedCallerRoles": ["orchestrator"]}
  ]
}`
	if err := os.WriteFile(filepath.Join(root, "tooling.json"), []byte(tooling), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestBuildSummarisesEveryRole(t *testing.T) {
	doc, err := Build(tree(t))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if got, want := doc.Version, Version; got != want {
		t.Fatalf("version = %d, want %d", got, want)
	}
	if len(doc.Agents) != 2 {
		t.Fatalf("agents = %d, want 2", len(doc.Agents))
	}
	if got, want := doc.Agents[0].Agent, "implementer"; got != want {
		t.Fatalf("agents are not sorted: first = %q", got)
	}
	orchestrator, ok := doc.Entry("orchestrator")
	if !ok {
		t.Fatal("orchestrator is missing from the catalog")
	}
	if got, want := strings.Join(orchestrator.Skills, ","), "session-notes-update,worktree-sweep"; got != want {
		t.Fatalf("orchestrator skills = %q, want %q", got, want)
	}
	if got, want := strings.Join(orchestrator.Callable, ","), "run-implementation,run-plan"; got != want {
		t.Fatalf("orchestrator callable = %q, want %q", got, want)
	}
	if len(orchestrator.Operations) != 0 {
		t.Fatalf("orchestrator operations = %v, want none", orchestrator.Operations)
	}
	implementation, _ := doc.Entry("implementer")
	if got, want := strings.Join(implementation.Operations, ","), "run-implementation"; got != want {
		t.Fatalf("implementer operations = %q, want %q", got, want)
	}
	if !strings.Contains(implementation.Role.Text, "Responsibility of implementer") {
		t.Fatal("catalog entry does not carry the role text the planner reads")
	}
}

func TestBuildRefusesRoleWithoutMission(t *testing.T) {
	root := tree(t)
	text := "# orchestrator\n\nNo mission line here.\n"
	if err := os.WriteFile(filepath.Join(root, "orchestrator", RoleFile), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Build(root)
	if !errors.Is(err, ErrCatalog) || !strings.Contains(err.Error(), MissionPrefix) {
		t.Fatalf("Build(no mission) = %v, want a refusal naming %q", err, MissionPrefix)
	}
}

func TestBuildRefusesIncompleteContract(t *testing.T) {
	root := tree(t)
	if err := os.Remove(filepath.Join(root, "orchestrator", InvariantsFile)); err != nil {
		t.Fatal(err)
	}
	_, err := Build(root)
	if !errors.Is(err, ErrCatalog) || !strings.Contains(err.Error(), InvariantsFile) {
		t.Fatalf("Build(no invariants) = %v, want a refusal naming %s", err, InvariantsFile)
	}
}

func TestVerifyContractBindsPacketsToTheCatalog(t *testing.T) {
	doc, err := Build(tree(t))
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := doc.Entry("orchestrator")
	bindings := map[string]map[string]string{"orchestrator": {
		PreconditionsFile:  entry.Preconditions.SHA256,
		PostconditionsFile: entry.Postconditions.SHA256,
		InvariantsFile:     entry.Invariants.SHA256,
	}}
	if err := doc.VerifyContract(bindings); err != nil {
		t.Fatalf("VerifyContract(matching): %v", err)
	}
	bindings["orchestrator"][InvariantsFile] = strings.Repeat("c", 64)
	err = doc.VerifyContract(bindings)
	if !errors.Is(err, ErrCatalog) || !strings.Contains(err.Error(), InvariantsFile) {
		t.Fatalf("VerifyContract(drifted) = %v, want a rebuild refusal naming %s", err, InvariantsFile)
	}
}

func TestBuildRefusesTreeWithoutRoles(t *testing.T) {
	_, err := Build(t.TempDir())
	if !errors.Is(err, ErrCatalog) || !strings.Contains(err.Error(), "no role directories") {
		t.Fatalf("Build(empty) = %v, want ErrCatalog naming the missing roles", err)
	}
}

func TestEncodeLoadRoundTrip(t *testing.T) {
	built, err := Build(tree(t))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := built.Encode()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(path, encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(loaded.Agents) != len(built.Agents) {
		t.Fatalf("round trip lost agents: %d != %d", len(loaded.Agents), len(built.Agents))
	}
	roles := map[string]string{}
	for _, entry := range loaded.Agents {
		roles[entry.Agent] = entry.Role.SHA256
	}
	if err := loaded.Verify(roles); err != nil {
		t.Fatalf("Verify(own digests): %v", err)
	}
}

func TestVerifyRequiresExactCoverage(t *testing.T) {
	full, err := Build(tree(t))
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]string{}
	for _, entry := range full.Agents {
		roles[entry.Agent] = entry.Role.SHA256
	}

	// A catalog built before a role existed cannot plan for that role.
	partial := &Catalog{Version: Version, Agents: []Entry{full.Agents[1]}}
	err = partial.Verify(roles)
	if !errors.Is(err, ErrCatalog) || !strings.Contains(err.Error(), "does not cover agent") ||
		!strings.Contains(err.Error(), `"implementer"`) {
		t.Fatalf("Verify(partial) = %v, want the missing agent named", err)
	}

	// A catalog carrying an agent the configuration does not define would let a
	// route name something no packet can launch.
	ghost := full.Agents[1]
	ghost.Agent = "ghost"
	extra := &Catalog{Version: Version, Agents: append(append([]Entry{}, full.Agents...), ghost)}
	err = extra.Verify(roles)
	if !errors.Is(err, ErrCatalog) || !strings.Contains(err.Error(), `covers agent "ghost"`) ||
		!strings.Contains(err.Error(), "does not define") {
		t.Fatalf("Verify(ghost) = %v, want the ghost agent named", err)
	}
}

func TestVerifyDetectsAStaleRole(t *testing.T) {
	doc, err := Build(tree(t))
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]string{}
	for _, entry := range doc.Agents {
		roles[entry.Agent] = entry.Role.SHA256
	}
	roles["orchestrator"] = strings.Repeat("b", 64)

	err = doc.Verify(roles)
	if !errors.Is(err, ErrCatalog) || !strings.Contains(err.Error(), "rebuild the catalog") {
		t.Fatalf("Verify(stale) = %v, want a rebuild refusal", err)
	}
}

func TestLoadRefusesEditedRoleText(t *testing.T) {
	doc, err := Build(tree(t))
	if err != nil {
		t.Fatal(err)
	}
	doc.Agents[0].Role.Text += "\nan extra line that was never digested\n"
	encoded, err := doc.Encode()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(path, encoded, 0o644); err != nil {
		t.Fatal(err)
	}

	_, err = Load(path)
	if !errors.Is(err, ErrCatalog) || !strings.Contains(err.Error(), "does not match its digest") {
		t.Fatalf("Load(edited) = %v, want a digest refusal", err)
	}
}

func TestLoadRefusesDuplicateAgent(t *testing.T) {
	doc, err := Build(tree(t))
	if err != nil {
		t.Fatal(err)
	}
	duplicate := doc.Agents[0]
	doc.Agents = append(doc.Agents, duplicate)
	encoded, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(path, encoded, 0o644); err != nil {
		t.Fatal(err)
	}

	_, err = Load(path)
	if !errors.Is(err, ErrCatalog) || !strings.Contains(err.Error(), "appears twice") {
		t.Fatalf("Load(duplicate) = %v, want a duplicate refusal", err)
	}
}
