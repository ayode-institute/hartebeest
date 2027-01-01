// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package router

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

func evidenceRequirement(field, equals string) machine.Requirement {
	req := machine.Requirement{Condition: "reviewer:P1", Check: "evidence", Evidence: "change.built", Field: field}
	if equals != "" {
		req.Equals = json.RawMessage(equals)
	}
	return req
}

func TestEvidenceRequirementChecksFieldsAndArrays(t *testing.T) {
	dir := t.TempDir()
	doc := map[string]any{
		"status":     "built",
		"deployable": true,
		"dirtyState": map[string]any{"verified": true},
		"executions": []any{
			map[string]any{"suffix": "database-schema", "success": true},
			map[string]any{"suffix": "documentation", "success": true},
		},
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	history := []Evidence{{Name: "change.built", Path: writeRouterEvidence(t, dir, "built.json", string(encoded))}}
	edge := machine.Edge{To: "feature-reviewing", Requires: []machine.Requirement{
		evidenceRequirement("status", `"built"`),
		evidenceRequirement("deployable", `true`),
		evidenceRequirement("dirtyState.verified", `true`),
		{Condition: "reviewer:P1", Check: "evidence", Evidence: "change.built", ArrayField: "executions", Field: "success", Equals: json.RawMessage(`true`)},
	}}
	if err := Entry(context.Background(), edge, Env{History: history}); err != nil {
		t.Fatalf("complete evidence refused: %v", err)
	}
	doc["status"] = "blocked"
	encoded, _ = json.Marshal(doc)
	history = []Evidence{{Name: "change.built", Path: writeRouterEvidence(t, dir, "blocked.json", string(encoded))}}
	err = Entry(context.Background(), edge, Env{History: history})
	if err == nil || !strings.Contains(err.Error(), "change.built.status is \"blocked\", want \"built\"") {
		t.Fatalf("blocked status refusal = %v", err)
	}
	doc["status"] = "built"
	doc["executions"] = []any{map[string]any{"success": true}, map[string]any{"success": false}}
	encoded, _ = json.Marshal(doc)
	history = []Evidence{{Name: "change.built", Path: writeRouterEvidence(t, dir, "partial.json", string(encoded))}}
	err = Entry(context.Background(), edge, Env{History: history})
	if err == nil || !strings.Contains(err.Error(), "change.built.executions[1].success is false, want true") {
		t.Fatalf("failed execution refusal = %v; want element diagnostic", err)
	}
	doc["status"] = "built"
	doc["executions"] = []any{}
	encoded, _ = json.Marshal(doc)
	history = []Evidence{{Name: "change.built", Path: writeRouterEvidence(t, dir, "empty.json", string(encoded))}}
	err = Entry(context.Background(), edge, Env{History: history})
	if err == nil || !strings.Contains(err.Error(), "change.built.executions is empty") {
		t.Fatalf("empty executions refusal = %v", err)
	}
}

func TestEvidenceRequirementComparesHeadAndAnotherEvidence(t *testing.T) {
	worktree := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"add", "file.txt"}, {"-c", "user.email=t@example.invalid", "-c", "user.name=T", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture"}} {
		if args[0] == "add" {
			if err := os.WriteFile(filepath.Join(worktree, "file.txt"), []byte("fixture\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		runRouterGit(t, worktree, args...)
	}
	head := runRouterGit(t, worktree, "rev-parse", "HEAD")
	dir := t.TempDir()
	built := writeRouterEvidence(t, dir, "built.json", `{"head":"`+head+`"}`)
	checkpointed := writeRouterEvidence(t, dir, "checkpointed.json", `{"checkpoint":"`+head+`"}`)
	history := []Evidence{
		{Name: "change.checkpointed", Path: checkpointed},
		{Name: "change.built", Path: built},
	}
	edge := machine.Edge{To: "feature-reviewing", Requires: []machine.Requirement{
		{Condition: "reviewer:P1", Check: "evidence", Evidence: "change.built", Field: "head", MatchesHead: true},
		{Condition: "reviewer:P1", Check: "evidence", Evidence: "change.built", Field: "head", MatchesEvidence: "change.checkpointed", MatchesField: "checkpoint"},
	}}
	if err := Entry(context.Background(), edge, Env{Cwd: worktree, History: history}); err != nil {
		t.Fatalf("matching candidate-head evidence refused: %v", err)
	}
	if err := os.WriteFile(filepath.Join(worktree, "next.txt"), []byte("next\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runRouterGit(t, worktree, "add", "next.txt")
	runRouterGit(t, worktree, "-c", "user.email=t@example.invalid", "-c", "user.name=T", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "next")
	next := runRouterGit(t, worktree, "rev-parse", "HEAD")
	err := Entry(context.Background(), edge, Env{Cwd: worktree, History: history})
	if err == nil || !strings.Contains(err.Error(), "want current worktree HEAD") || !strings.Contains(err.Error(), next) {
		t.Fatalf("stale-head refusal = %v; want current HEAD %s", err, next)
	}
	built = writeRouterEvidence(t, dir, "built-mismatch.json", `{"head":"`+next+`"}`)
	checkpointed = writeRouterEvidence(t, dir, "checkpointed-mismatch.json", `{"checkpoint":"`+head+`"}`)
	history = []Evidence{
		{Name: "change.checkpointed", Path: checkpointed},
		{Name: "change.built", Path: built},
	}
	err = Entry(context.Background(), edge, Env{Cwd: worktree, History: history})
	if err == nil || !strings.Contains(err.Error(), "change.checkpointed.checkpoint") {
		t.Fatalf("checkpoint mismatch refusal = %v", err)
	}
}

func TestEvidenceRequirementIsKnownCheckAndRequiresProducedEvidence(t *testing.T) {
	if !KnownCheck("evidence") || !KnownCheckFor(nil, "evidence") {
		t.Fatal("declarative evidence check is not registered")
	}
	found := false
	for _, name := range Checks() {
		if name == "evidence" {
			found = true
		}
	}
	if !found {
		t.Fatal("machine checks omits evidence")
	}
	edge := machine.Edge{To: "review", Requires: []machine.Requirement{evidenceRequirement("status", `"built"`)}}
	err := Entry(context.Background(), edge, Env{})
	if err == nil || !strings.Contains(err.Error(), "change.built was not produced") {
		t.Fatalf("missing evidence refusal = %v", err)
	}
}

func writeRouterEvidence(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func runRouterGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = dir
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}
