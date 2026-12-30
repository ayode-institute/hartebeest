// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/config"
	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/packet"
)

const testAgents = `{
  "providers": {
    "vercel": {
      "api": "chat-completions",
      "base_url": "https://example.invalid/v1",
      "api_key_env": "TEST_KEY",
      "models": {
        "flash": {
          "id": "test/flash",
          "context_window_tokens": 1000
        }
      }
    }
  },
  "agents": {
    "route-planner": {"selection": "preferred", "choices": [{"provider": "vercel", "model": "flash"}]},
    "planner": {"selection": "preferred", "choices": [{"provider": "vercel", "model": "flash"}]},
    "plan-reviewer": {"selection": "preferred", "choices": [{"provider": "vercel", "model": "flash"}]},
    "implementer": {"selection": "preferred", "choices": [{"provider": "vercel", "model": "flash"}]},
    "reviewer": {"selection": "preferred", "choices": [{"provider": "vercel", "model": "flash"}]},
    "merger": {"selection": "preferred", "choices": [{"provider": "vercel", "model": "flash"}]}
  }
}`

const testMachine = `{
  "version": 2,
  "id": "repository-change",
  "start": "planned",
  "states": {
    "planned": {
      "agents": [
        "planner"
      ],
      "next": [
        {
          "to": "plan-reviewed",
          "when": [
            {
              "evidence": "plan.accepted",
              "field": "status",
              "equals": "accepted"
            }
          ]
        },
        {
          "to": "disposition",
          "when": [
            {
              "evidence": "plan.accepted",
              "field": "status",
              "equals": "refused"
            }
          ]
        }
      ],
      "exit": [
        "plan.accepted"
      ],
      "evidence": {
        "plan.accepted": {
          "status": "string",
          "plan": "string"
        }
      }
    },
    "plan-reviewed": {
      "agents": [
        "plan-reviewer"
      ],
      "next": [
        {
          "to": "implemented",
          "when": [
            {
              "evidence": "plan-review.verdict",
              "field": "routing",
              "equals": "approve"
            }
          ]
        },
        {
          "to": "planned",
          "when": [
            {
              "evidence": "plan-review.verdict",
              "field": "routing",
              "equals": "revise"
            }
          ]
        },
        {
          "to": "disposition",
          "when": [
            {
              "evidence": "plan-review.verdict",
              "field": "routing",
              "equals": "blocked"
            }
          ]
        }
      ],
      "exit": [
        "plan-review.verdict"
      ],
      "evidence": {
        "plan-review.verdict": {
          "routing": "string",
          "findings": "array"
        }
      }
    },
    "implemented": {
      "agents": [
        "implementer"
      ],
      "next": [
        {
          "to": "reviewed",
          "when": [
            {
              "evidence": "change.checkpointed",
              "field": "status",
              "equals": "complete"
            }
          ]
        },
        {
          "to": "planned",
          "when": [
            {
              "evidence": "change.checkpointed",
              "field": "status",
              "equals": "replan"
            }
          ]
        },
        {
          "to": "disposition",
          "when": [
            {
              "evidence": "change.checkpointed",
              "field": "status",
              "equals": "refused"
            }
          ]
        }
      ],
      "exit": [
        "change.checkpointed"
      ],
      "evidence": {
        "change.checkpointed": {
          "status": "string",
          "commit": "string",
          "check": "string"
        }
      }
    },
    "reviewed": {
      "agents": [
        "reviewer"
      ],
      "next": [
        {
          "to": "merged",
          "when": [
            {
              "evidence": "change-review.verdict",
              "field": "verdict",
              "equals": "approve"
            }
          ]
        },
        {
          "to": "implemented",
          "when": [
            {
              "evidence": "change-review.verdict",
              "field": "verdict",
              "equals": "request_changes"
            }
          ]
        },
        {
          "to": "disposition",
          "when": [
            {
              "evidence": "change-review.verdict",
              "field": "verdict",
              "equals": "blocked"
            }
          ]
        }
      ],
      "exit": [
        "change-review.verdict"
      ],
      "evidence": {
        "change-review.verdict": {
          "verdict": "string",
          "findings": "array"
        }
      }
    },
    "merged": {
      "agents": [
        "merger"
      ],
      "next": [
        {
          "to": "closed",
          "when": [
            {
              "evidence": "change.merged",
              "field": "status",
              "equals": "merged"
            }
          ]
        },
        {
          "to": "disposition",
          "when": [
            {
              "evidence": "change.merged",
              "field": "status",
              "equals": "refused"
            }
          ]
        }
      ],
      "exit": [
        "change.merged"
      ],
      "evidence": {
        "change.merged": {
          "status": "string",
          "commit": "string"
        }
      }
    },
    "disposition": {
      "agents": [
        "planner"
      ],
      "next": [
        {
          "to": "planned",
          "when": [
            {
              "evidence": "work.disposition",
              "field": "outcome",
              "equals": "revise"
            }
          ]
        },
        {
          "to": "implemented",
          "when": [
            {
              "evidence": "work.disposition",
              "field": "outcome",
              "equals": "resume"
            }
          ]
        },
        {
          "to": "closed",
          "when": [
            {
              "evidence": "work.disposition",
              "field": "outcome",
              "equals": "close"
            }
          ]
        }
      ],
      "exit": [
        "work.disposition"
      ],
      "evidence": {
        "work.disposition": {
          "outcome": "string"
        }
      }
    },
    "closed": {
      "agents": [
        "planner"
      ],
      "next": [],
      "exit": [
        "route.closed"
      ],
      "evidence": {
        "route.closed": {
          "outcome": "string",
          "delivered": "boolean"
        }
      }
    }
  },
  "terminalStates": [
    "closed"
  ],
  "holdingStates": [
    "disposition"
  ],
  "maxVisits": 4,
  "onExhausted": "disposition"
}
`

func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	agentsRoot := filepath.Join(root, agentsDirectory)
	writeFile(t, filepath.Join(agentsRoot, agentsFile), testAgents)
	writeFile(t, filepath.Join(agentsRoot, machineFile), testMachine)
	writeFile(t, filepath.Join(agentsRoot, repositoryFile), "# Repository\n\nCommands: make check.\n")
	writeFile(t, filepath.Join(agentsRoot, workflowFile), "# Workflow\n\nFive steps.\n")
	for _, agent := range []string{"route-planner", "planner", "plan-reviewer", "implementer", "reviewer", "merger"} {
		dir := filepath.Join(agentsRoot, rolesDirectory, agent)
		writeFile(t, filepath.Join(dir, "role.md"), "# "+agent+"\n\n**Mission:** Do the "+agent+" work.\n")
		writeFile(t, filepath.Join(dir, "preconditions.md"), "# Preconditions\n\nP1 must hold.\n")
		writeFile(t, filepath.Join(dir, "postconditions.md"), "# Postconditions\n\nC1 must hold.\n")
		writeFile(t, filepath.Join(dir, "invariants.md"), "# Invariants\n\nI1 must hold.\n")
	}
	return root
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runHC(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestValidateAcceptsRepositoryWorkflow(t *testing.T) {
	root := fixture(t)
	code, stdout, stderr := runHC(t, "validate", "--root", root)
	if code != 0 {
		t.Fatalf("validate = %d; stderr:\n%s", code, stderr)
	}
	if !strings.Contains(stdout, "6 agents") || !strings.Contains(stdout, "closed") {
		t.Fatalf("unexpected summary: %q", stdout)
	}
}

// newLayoutFixture exercises the standardized repository layout: prefixed
// agent names, schemas under role directories, state machines in a directory,
// no .agents/repository.md or .agents/workflow.md, and symlinks under the
// harness skill aliases and role tools.
func newLayoutFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	agentsRoot := filepath.Join(root, agentsDirectory)
	writeFile(t, filepath.Join(root, "AGENTS.md"), "# Repository\n\nCommands: make check.\n")
	writeFile(t, filepath.Join(agentsRoot, agentsReadmeFile), "# Workflow\n\nRole layout and workflow.\n")

	roles := map[string]string{
		"route-planner": "agent-route-planner",
		"planner":       "agent-planner",
		"plan-reviewer": "agent-plan-reviewer",
		"implementer":   "agent-implementer",
		"reviewer":      "agent-reviewer",
		"merger":        "agent-merger",
		"supervisor":    "agent-supervisor",
		"arbiter":       "agent-arbiter",
	}
	agents := map[string]any{}
	for _, agent := range roles {
		agents[agent] = map[string]any{
			"selection":   "preferred",
			"choices":     []any{map[string]any{"provider": "vercel", "model": "flash"}},
			"description": "Does the " + agent + " work.",
			"entrySchema": ".agents/roles/" + agent + "/schemas/entry.schema.json",
			"exitSchema":  ".agents/roles/" + agent + "/schemas/exit.schema.json",
		}
		dir := filepath.Join(agentsRoot, rolesDirectory, agent)
		writeFile(t, filepath.Join(dir, "role.md"), "# "+agent+"\n\n**Mission:** Do the "+agent+" work.\n")
		writeFile(t, filepath.Join(dir, "preconditions.md"), "# Preconditions\n\nP1 must hold.\n")
		writeFile(t, filepath.Join(dir, "postconditions.md"), "# Postconditions\n\nC1 must hold.\n")
		writeFile(t, filepath.Join(dir, "invariants.md"), "# Invariants\n\nI1 must hold.\n")
		writeFile(t, filepath.Join(dir, "schemas", "entry.schema.json"), `{"type":"object","required":["agent"],"properties":{"agent":{"type":"string"}}}`)
		writeFile(t, filepath.Join(dir, "schemas", "exit.schema.json"), `{"type":"object","required":["agent"],"properties":{"agent":{"type":"string"}}}`)
	}
	writeJSONFile(t, filepath.Join(agentsRoot, agentsFile), map[string]any{
		"providers": map[string]any{
			"vercel": map[string]any{
				"api":         "chat-completions",
				"base_url":    "https://example.invalid/v1",
				"api_key_env": "TEST_KEY",
				"models":      map[string]any{"flash": map[string]any{"id": "test/flash", "context_window_tokens": 1000}},
			},
		},
		"agents": agents,
	})

	machine := testMachine
	for from, to := range map[string]string{
		`"planner"`:       `"agent-planner"`,
		`"plan-reviewer"`: `"agent-plan-reviewer"`,
		`"implementer"`:   `"agent-implementer"`,
		`"reviewer"`:      `"agent-reviewer"`,
		`"merger"`:        `"agent-merger"`,
	} {
		machine = strings.ReplaceAll(machine, from, to)
	}
	machineDoc := map[string]any{}
	if err := json.Unmarshal([]byte(machine), &machineDoc); err != nil {
		t.Fatal(err)
	}
	machineDoc["id"] = "issue-delivery"
	writeJSONFile(t, filepath.Join(agentsRoot, stateMachinesDirectory, "issue-delivery.json"), machineDoc)

	// Harness alias symlinks and role tool links are not compiled source bytes.
	if err := os.MkdirAll(filepath.Join(agentsRoot, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../roles/agent-planner/role.md", filepath.Join(agentsRoot, "skills", "planner-role")); err != nil {
		t.Fatal(err)
	}
	toolsDir := filepath.Join(agentsRoot, rolesDirectory, "agent-planner", "tools")
	if err := os.MkdirAll(toolsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../outside-operation", filepath.Join(toolsDir, "operation")); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestValidateAcceptsStateMachinesDirectoryLayout(t *testing.T) {
	root := newLayoutFixture(t)
	code, stdout, stderr := runHC(t, "validate", "--root", root)
	if code != 0 {
		t.Fatalf("validate = %d; stderr:\n%s", code, stderr)
	}
	if !strings.Contains(stdout, "8 agents") || !strings.Contains(stdout, "7 states") {
		t.Fatalf("unexpected summary: %q", stdout)
	}
}

func TestCompileRewritesSchemasAndResolvesSpecialAgents(t *testing.T) {
	root := newLayoutFixture(t)
	out := filepath.Join(t.TempDir(), "compiled")
	code, _, stderr := runHC(t, "compile", "--root", root, "--output", out)
	if code != 0 {
		t.Fatalf("compile = %d; stderr:\n%s", code, stderr)
	}
	cfg, err := config.Load(filepath.Join(out, compiledAgents))
	if err != nil {
		t.Fatalf("compiled configuration is not loadable: %v", err)
	}
	if got := cfg.RoutePlannerAgent(); got != "agent-route-planner" {
		t.Fatalf("route planner = %q, want agent-route-planner", got)
	}
	for special, want := range map[string]string{
		"route-planner":        "agent-route-planner",
		"transition-validator": "agent-supervisor",
		"arbiter":              "agent-arbiter",
	} {
		got, ok := cfg.SpecialAgent(special)
		if !ok || got.Agent != want {
			t.Fatalf("special agent %q = %+v (%v), want %q", special, got, ok, want)
		}
	}
	schema := cfg.AgentSchemas("agent-planner")
	if schema.Entry == nil || schema.Exit == nil {
		t.Fatalf("agent-planner schemas not resolved: %+v", schema)
	}
	wantEntry := filepath.Join(out, compiledPackets, "agent-planner", "schemas", "entry.schema.json")
	if schema.EntryPath != wantEntry {
		t.Fatalf("entry schema path = %q, want %q", schema.EntryPath, wantEntry)
	}
	contexts := map[string]string{
		repositoryFile: "# Repository\n\nCommands: make check.\n",
		workflowFile:   "# Workflow\n\nRole layout and workflow.\n",
	}
	for name, want := range contexts {
		data, err := os.ReadFile(filepath.Join(out, compiledContext, name))
		if err != nil {
			t.Fatalf("context %s: %v", name, err)
		}
		if string(data) != want {
			t.Fatalf("context %s = %q, want %q", name, data, want)
		}
	}
	// The role's tools link is excluded from its packet and from provenance.
	if _, err := os.Stat(filepath.Join(out, compiledPackets, "agent-planner", "tools")); !os.IsNotExist(err) {
		t.Fatalf("compiled packet kept role tools: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(out, provenanceFileName))
	if err != nil {
		t.Fatal(err)
	}
	var provenance provenanceDocument
	if err := json.Unmarshal(raw, &provenance); err != nil {
		t.Fatal(err)
	}
	for _, source := range provenance.Sources {
		if source.Path == ".agents/skills/planner-role" {
			t.Fatalf("provenance listed a symlink source: %+v", source)
		}
	}
}

func TestStateMachinesDirectoryRequiresSelectionWhenMultiple(t *testing.T) {
	root := newLayoutFixture(t)
	path := filepath.Join(root, agentsDirectory, stateMachinesDirectory, "issue-delivery.json")
	doc := readJSONFile(t, path)
	doc["id"] = "pr-review"
	writeJSONFile(t, filepath.Join(root, agentsDirectory, stateMachinesDirectory, "pr-review.json"), doc)

	code, _, stderr := runHC(t, "validate", "--root", root)
	if code == 0 {
		t.Fatal("multiple state machines without --machine were accepted")
	}
	if !strings.Contains(stderr, "multiple state machines") || !strings.Contains(stderr, "pr-review") {
		t.Fatalf("error does not name the selection: %s", stderr)
	}
	if code, _, stderr := runHC(t, "validate", "--root", root, "--machine", "pr-review"); code != 0 {
		t.Fatalf("validate --machine pr-review: %s", stderr)
	}
	out := filepath.Join(t.TempDir(), "compiled")
	if code, _, stderr := runHC(t, "compile", "--root", root, "--machine", "pr-review", "--output", out); code != 0 {
		t.Fatalf("compile --machine pr-review: %s", stderr)
	}
	if got := readJSONFile(t, filepath.Join(out, compiledMachine))["id"]; got != "pr-review" {
		t.Fatalf("compiled machine id = %v, want pr-review", got)
	}
}

func TestValidateRejectsResolvedRoutePlannerAsStepAgent(t *testing.T) {
	root := newLayoutFixture(t)
	path := filepath.Join(root, agentsDirectory, stateMachinesDirectory, "issue-delivery.json")
	doc := readJSONFile(t, path)
	doc["states"].(map[string]any)["planned"].(map[string]any)["agents"] = []any{"agent-route-planner"}
	writeJSONFile(t, path, doc)
	code, _, stderr := runHC(t, "validate", "--root", root)
	if code == 0 {
		t.Fatal("a machine admitting agent-route-planner was accepted")
	}
	if !strings.Contains(stderr, "agent-route-planner") {
		t.Fatalf("error does not name the resolved route planner: %s", stderr)
	}
}

func TestValidateRejectsMergedTerminal(t *testing.T) {
	root := fixture(t)
	doc := readMachine(t, root)
	states := doc["states"].(map[string]any)
	delete(states, "closed")
	states["disposition"].(map[string]any)["next"] = []any{
		map[string]any{"to": "merged", "when": []any{map[string]any{"evidence": "work.disposition", "field": "outcome", "equals": "close"}}},
	}
	states["merged"].(map[string]any)["next"] = []any{}
	doc["terminalStates"] = []any{"merged"}
	delete(doc, "holdingStates")
	delete(doc, "onExhausted")
	writeMachine(t, root, doc)

	code, _, stderr := runHC(t, "validate", "--root", root)
	if code == 0 {
		t.Fatal("a machine with a merged terminal was accepted")
	}
	if !strings.Contains(stderr, "merged") || !strings.Contains(stderr, "terminal") {
		t.Fatalf("error does not name the merged terminal: %s", stderr)
	}
}

func TestValidateRejectsUnknownTerminal(t *testing.T) {
	root := fixture(t)
	body := strings.ReplaceAll(testMachine, "\"closed\"", "\"archived\"")
	writeFile(t, filepath.Join(root, agentsDirectory, machineFile), body)
	code, _, stderr := runHC(t, "validate", "--root", root)
	if code == 0 {
		t.Fatal("a machine with an archived terminal was accepted")
	}
	if !strings.Contains(stderr, "archived") {
		t.Fatalf("error does not name the unknown terminal: %s", stderr)
	}
}

func TestValidateRequiresRepoOwnedRoutePlanner(t *testing.T) {
	root := fixture(t)
	doc := readJSONFile(t, filepath.Join(root, agentsDirectory, agentsFile))
	delete(doc["agents"].(map[string]any), "route-planner")
	writeJSONFile(t, filepath.Join(root, agentsDirectory, agentsFile), doc)
	code, _, stderr := runHC(t, "validate", "--root", root)
	if code == 0 {
		t.Fatal("a workflow without a route-planner agent was accepted")
	}
	if !strings.Contains(stderr, routePlannerAgent) {
		t.Fatalf("error does not name %s: %s", routePlannerAgent, stderr)
	}
}

func TestValidateRejectsUnknownStateAgent(t *testing.T) {
	root := fixture(t)
	doc := readMachine(t, root)
	doc["states"].(map[string]any)["planned"].(map[string]any)["agents"] = []any{"ghost"}
	writeMachine(t, root, doc)
	code, _, stderr := runHC(t, "validate", "--root", root)
	if code == 0 {
		t.Fatal("a machine admitting an undefined agent was accepted")
	}
	if !strings.Contains(stderr, "ghost") {
		t.Fatalf("error does not name the undefined agent: %s", stderr)
	}
}

func TestValidateRejectsRoutePlannerAsStepAgent(t *testing.T) {
	root := fixture(t)
	doc := readMachine(t, root)
	doc["states"].(map[string]any)["planned"].(map[string]any)["agents"] = []any{"route-planner"}
	writeMachine(t, root, doc)
	code, _, stderr := runHC(t, "validate", "--root", root)
	if code == 0 {
		t.Fatal("a machine admitting the route planner as a step agent was accepted")
	}
	if !strings.Contains(stderr, routePlannerAgent) {
		t.Fatalf("error does not name %s: %s", routePlannerAgent, stderr)
	}
}

func TestValidateRejectsMissingRoleFile(t *testing.T) {
	root := fixture(t)
	if err := os.Remove(filepath.Join(root, agentsDirectory, rolesDirectory, "planner", "invariants.md")); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runHC(t, "validate", "--root", root)
	if code == 0 {
		t.Fatal("a role without its invariants was accepted")
	}
	if !strings.Contains(stderr, "invariants.md") {
		t.Fatalf("error does not name the missing file: %s", stderr)
	}
}

func TestRepositoryDeclaresLaunchablePukuMCP(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "compiled")
	code, _, stderr := runHC(t, "compile", "--root", root, "--output", out)
	if code != 0 {
		t.Fatalf("compile = %d; stderr:\n%s", code, stderr)
	}
	cfg, err := config.Load(filepath.Join(out, compiledAgents))
	if err != nil {
		t.Fatalf("compiled configuration is not loadable: %v", err)
	}
	server, ok := cfg.MCPServers()["puku"]
	if !ok {
		t.Fatal("compiled configuration has no puku MCP server")
	}
	if server.Path != "utilities/puku-mcp" || len(server.Build) == 0 || server.Ready != "/" {
		t.Fatalf("puku MCP server = %+v, want launchable wrapper with readiness at /", server)
	}
	for _, agent := range []string{"planner", "plan-reviewer", "implementer", "reviewer"} {
		permitted := cfg.MCPPermittedFor(agent)
		found := false
		for _, name := range permitted {
			found = found || name == "puku"
		}
		if !found {
			t.Errorf("agent %q is not permitted to use puku", agent)
		}
		permissions := cfg.MCPPermissionsFor(agent)
		if len(permissions) != 1 || permissions[0].Server != "puku" ||
			len(permissions[0].AllowedTools) != 1 || permissions[0].AllowedTools[0] != "*" {
			t.Errorf("agent %q puku allowlist = %+v, want wildcard", agent, permissions)
		}
	}
	for _, agent := range []string{"merger", "route-planner"} {
		if permitted := cfg.MCPPermittedFor(agent); len(permitted) != 0 {
			t.Errorf("agent %q has MCP permissions %q, want none", agent, permitted)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "utilities", "puku-mcp", "main.go")); err != nil {
		t.Fatalf("puku MCP wrapper: %v", err)
	}
}

func TestCompileWritesLoadableConfiguration(t *testing.T) {
	root := fixture(t)
	out := filepath.Join(t.TempDir(), "compiled")
	code, stdout, stderr := runHC(t, "compile", "--root", root, "--output", out)
	if code != 0 {
		t.Fatalf("compile = %d; stderr:\n%s", code, stderr)
	}
	if !strings.Contains(stdout, "compiled") {
		t.Fatalf("unexpected summary: %q", stdout)
	}
	cfg, err := config.Load(filepath.Join(out, compiledAgents))
	if err != nil {
		t.Fatalf("compiled configuration is not loadable: %v", err)
	}
	if got := cfg.RoutePlannerAgent(); got != routePlannerAgent {
		t.Fatalf("route planner = %q, want %q", got, routePlannerAgent)
	}
	if _, err := machine.Load(filepath.Join(out, compiledMachine)); err != nil {
		t.Fatalf("compiled machine is not loadable: %v", err)
	}
	for _, agent := range []string{"route-planner", "planner", "plan-reviewer", "implementer", "reviewer", "merger"} {
		if _, err := packet.Load(filepath.Join(out, compiledPackets, agent)); err != nil {
			t.Fatalf("packet %q is not loadable: %v", agent, err)
		}
	}
	projection, err := cfg.Projection()
	if err != nil {
		t.Fatalf("projection: %v", err)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(projection, &document); err != nil {
		t.Fatal(err)
	}
	if len(document) != 2 {
		t.Fatalf("projection carries %d nodes, want providers and agents only", len(document))
	}
	if _, ok := document["providers"]; !ok {
		t.Fatal("projection has no providers")
	}
	if _, ok := document["agents"]; !ok {
		t.Fatal("projection has no agents")
	}
	if _, err := os.Stat(filepath.Join(out, compiledProjection)); err != nil {
		t.Fatalf("projection file: %v", err)
	}
}

func TestCompileWritesProvenance(t *testing.T) {
	root := fixture(t)
	out := filepath.Join(t.TempDir(), "compiled")
	if code, _, stderr := runHC(t, "compile", "--root", root, "--output", out); code != 0 {
		t.Fatalf("compile: %s", stderr)
	}

	raw, err := os.ReadFile(filepath.Join(out, provenanceFileName))
	if err != nil {
		t.Fatalf("read provenance: %v", err)
	}
	var document provenanceDocument
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("decode provenance: %v", err)
	}
	if document.Version != 1 || document.Kind != "hc.compile" {
		t.Fatalf("provenance version/kind = %d/%q, want 1/hc.compile", document.Version, document.Kind)
	}

	expectedSources := []provenanceFile{}
	err = filepath.WalkDir(filepath.Join(root, agentsDirectory), func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		digest, err := fileSHA256(path)
		if err != nil {
			return err
		}
		expectedSources = append(expectedSources, provenanceFile{Path: filepath.ToSlash(rel), SHA256: digest})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(expectedSources, func(i, j int) bool { return expectedSources[i].Path < expectedSources[j].Path })
	if !reflect.DeepEqual(document.Sources, expectedSources) {
		t.Fatalf("provenance sources:\n got: %v\nwant: %v", document.Sources, expectedSources)
	}

	expectedOutputs := []provenanceFile{}
	err = filepath.WalkDir(out, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(out, path)
		if err != nil {
			return err
		}
		if filepath.ToSlash(rel) == provenanceFileName {
			return nil
		}
		digest, err := fileSHA256(path)
		if err != nil {
			return err
		}
		expectedOutputs = append(expectedOutputs, provenanceFile{Path: filepath.ToSlash(rel), SHA256: digest})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(expectedOutputs, func(i, j int) bool { return expectedOutputs[i].Path < expectedOutputs[j].Path })
	if !reflect.DeepEqual(document.Outputs, expectedOutputs) {
		t.Fatalf("provenance outputs:\n got: %v\nwant: %v", document.Outputs, expectedOutputs)
	}
	configDigest, err := fileSHA256(filepath.Join(out, compiledAgents))
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range document.Outputs {
		if output.Path == compiledAgents && output.SHA256 == configDigest {
			return
		}
	}
	t.Fatalf("provenance has no matching %s digest %s", compiledAgents, configDigest)
}

func boardEdges() map[string]any {
	return map[string]any{
		"planned->plan-reviewed":     map[string]any{"status": "Sprint Selected", "entrained": "add"},
		"plan-reviewed->planned":     map[string]any{"status": "Sprint Selected"},
		"plan-reviewed->implemented": map[string]any{"status": "Development"},
		"implemented->reviewed":      map[string]any{"status": "Ready for Code Review"},
		"implemented->planned":       map[string]any{"status": "Sprint Selected"},
		"reviewed->merged":           map[string]any{"status": "Ready for Development Deployment"},
		"reviewed->implemented":      map[string]any{"status": "Development"},
		"merged->closed":             map[string]any{},
		"planned->disposition":       map[string]any{"status": "Sprint Selected"},
		"plan-reviewed->disposition": map[string]any{"status": "Development"},
		"implemented->disposition":   map[string]any{"status": "Development"},
		"reviewed->disposition":      map[string]any{"status": "Development"},
		"merged->disposition":        map[string]any{"status": "Ready for Development Deployment"},
		"disposition->planned":       map[string]any{"status": "Sprint Selected"},
		"disposition->implemented":   map[string]any{"status": "Development"},
		"disposition->closed":        map[string]any{},
	}
}

func writeBoard(t *testing.T, root string, enabled bool, edges map[string]any) string {
	t.Helper()
	dir := filepath.Join(root, agentsDirectory, "board")
	if edges == nil {
		edges = boardEdges()
	}
	document := map[string]any{
		"version":  1,
		"enabled":  enabled,
		"provider": "github",
		"hook": map[string]any{
			"program":        ".agents/board/enqueue-transition.sh",
			"timeoutSeconds": 30,
		},
		"project": map[string]any{
			"owner":         "ayode-institute",
			"number":        8,
			"id":            "project-id",
			"statusFieldId": "status-field-id",
			"statusOptions": map[string]any{
				"Sprint Selected":                  "sprint",
				"Development":                      "development",
				"Ready for Code Review":            "review",
				"Ready for Development Deployment": "ready",
			},
		},
		"entrainedLabel": "proc-Entrained",
		"edges":          edges,
		"stops": map[string]any{
			"removeEntrainedLabel": true,
			"terminalStates":       []any{"closed"},
		},
	}
	writeJSONFile(t, filepath.Join(dir, "transition-map.json"), document)
	writeFile(t, filepath.Join(dir, "transition-handlers.json"), `[{"kind":"board-transition-test","program":".agents/board/transition-adaptor.py","ttlSeconds":120,"maxAttempts":5}]`)
	for _, name := range []string{"transition-adaptor.py", "enqueue-transition.sh"} {
		path := filepath.Join(dir, name)
		writeFile(t, path, "#!/bin/sh\nexit 0\n")
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestBoardValidateAndCompile(t *testing.T) {
	root := fixture(t)
	writeBoard(t, root, false, nil)
	if code, _, stderr := runHC(t, "validate", "--root", root); code != 0 {
		t.Fatalf("validate: %s", stderr)
	}
	out := filepath.Join(t.TempDir(), "compiled")
	if code, _, stderr := runHC(t, "compile", "--root", root, "--output", out); code != 0 {
		t.Fatalf("compile: %s", stderr)
	}
	for _, name := range []string{"transition-map.json", "transition-handlers.json", "transition-adaptor.py", "enqueue-transition.sh"} {
		if _, err := os.Stat(filepath.Join(out, "board", name)); err != nil {
			t.Fatalf("compiled board is missing %s: %v", name, err)
		}
	}
	info, err := os.Stat(filepath.Join(out, "board", "enqueue-transition.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatal("compiled hook lost its executable bit")
	}
}

func TestBoardEnabledAcceptsCompleteMap(t *testing.T) {
	root := fixture(t)
	writeBoard(t, root, true, nil)
	if code, _, stderr := runHC(t, "validate", "--root", root); code != 0 {
		t.Fatalf("validate: %s", stderr)
	}
}

func TestBoardEnabledRequiresEveryMachineEdge(t *testing.T) {
	root := fixture(t)
	edges := boardEdges()
	delete(edges, "implemented->reviewed")
	writeBoard(t, root, true, edges)
	code, _, stderr := runHC(t, "validate", "--root", root)
	if code == 0 {
		t.Fatal("an enabled board missing a machine edge was accepted")
	}
	if !strings.Contains(stderr, "implemented->reviewed") {
		t.Fatalf("error does not name the missing edge: %s", stderr)
	}
}

func TestBoardRejectsUnknownEdge(t *testing.T) {
	root := fixture(t)
	edges := boardEdges()
	edges["planned->ghost"] = map[string]any{}
	writeBoard(t, root, true, edges)
	code, _, stderr := runHC(t, "validate", "--root", root)
	if code == 0 {
		t.Fatal("a board edge absent from the machine was accepted")
	}
	if !strings.Contains(stderr, "planned->ghost") {
		t.Fatalf("error does not name the unknown edge: %s", stderr)
	}
}

func TestBoardRejectsUnknownStatus(t *testing.T) {
	root := fixture(t)
	edges := boardEdges()
	edges["implemented->reviewed"] = map[string]any{"status": "No Such Status"}
	writeBoard(t, root, true, edges)
	code, _, stderr := runHC(t, "validate", "--root", root)
	if code == 0 {
		t.Fatal("an unknown board status was accepted")
	}
	if !strings.Contains(stderr, "No Such Status") {
		t.Fatalf("error does not name the unknown status: %s", stderr)
	}
}

func TestBoardRejectsNonExecutableHook(t *testing.T) {
	root := fixture(t)
	dir := writeBoard(t, root, true, nil)
	if err := os.Chmod(filepath.Join(dir, "enqueue-transition.sh"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runHC(t, "validate", "--root", root)
	if code == 0 {
		t.Fatal("a non-executable board hook was accepted")
	}
	if !strings.Contains(stderr, "executable") {
		t.Fatalf("error does not name the executable requirement: %s", stderr)
	}
}

func TestCreateProjectionWritesOnlyTheProjection(t *testing.T) {
	root := fixture(t)
	out := filepath.Join(t.TempDir(), "projection.json")
	code, stdout, stderr := runHC(t, "create-projection", "--root", root, "--output", out)
	if code != 0 {
		t.Fatalf("create-projection = %d; stderr:\n%s", code, stderr)
	}
	if !strings.Contains(stdout, "projection") {
		t.Fatalf("unexpected summary: %q", stdout)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	if len(document) != 2 {
		t.Fatalf("projection carries %d nodes, want providers and agents only", len(document))
	}
	if _, ok := document["providers"]; !ok {
		t.Fatal("projection has no providers")
	}
	if _, ok := document["agents"]; !ok {
		t.Fatal("projection has no agents")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(out), compiledAgents)); !os.IsNotExist(err) {
		t.Fatalf("create-projection wrote a compiled tree beside the projection: %v", err)
	}
}

func TestCreateProjectionDoesNotWriteProvenance(t *testing.T) {
	root := fixture(t)
	dir := t.TempDir()
	out := filepath.Join(dir, compiledProjection)
	if code, _, stderr := runHC(t, "create-projection", "--root", root, "--output", out); code != 0 {
		t.Fatalf("create-projection: %s", stderr)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != compiledProjection {
		t.Fatalf("create-projection output directory contains %v, want only %s", entries, compiledProjection)
	}
}

func TestCreateProjectionStdout(t *testing.T) {
	root := fixture(t)
	code, stdout, stderr := runHC(t, "create-projection", "--root", root)
	if code != 0 {
		t.Fatalf("create-projection = %d; stderr:\n%s", code, stderr)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &document); err != nil {
		t.Fatalf("stdout is not a projection: %v\n%s", err, stdout)
	}
	if len(document) != 2 {
		t.Fatalf("projection carries %d nodes, want providers and agents only", len(document))
	}
}

func TestCompileIsDeterministic(t *testing.T) {
	root := fixture(t)
	first := filepath.Join(t.TempDir(), "first")
	second := filepath.Join(t.TempDir(), "second")
	for _, out := range []string{first, second} {
		if code, _, stderr := runHC(t, "compile", "--root", root, "--output", out); code != 0 {
			t.Fatalf("compile %s: %s", out, stderr)
		}
	}
	if got, want := treeDigest(t, first), treeDigest(t, second); got != want {
		t.Fatalf("compiled output is not deterministic:\n%s\n%s", got, want)
	}
}

func TestCompileDoesNotModifySource(t *testing.T) {
	root := fixture(t)
	before := treeDigest(t, filepath.Join(root, agentsDirectory))
	out := filepath.Join(t.TempDir(), "compiled")
	if code, _, stderr := runHC(t, "compile", "--root", root, "--output", out); code != 0 {
		t.Fatalf("compile: %s", stderr)
	}
	if got := treeDigest(t, filepath.Join(root, agentsDirectory)); got != before {
		t.Fatal("compile modified the .agents source tree")
	}
}

func TestCompileRefusesNonEmptyOutputWithoutForce(t *testing.T) {
	root := fixture(t)
	out := filepath.Join(t.TempDir(), "compiled")
	writeFile(t, filepath.Join(out, "keep"), "do not replace\n")
	code, _, stderr := runHC(t, "compile", "--root", root, "--output", out)
	if code == 0 {
		t.Fatal("compile replaced a non-empty output without --force")
	}
	if !strings.Contains(stderr, "--force") {
		t.Fatalf("error does not name --force: %s", stderr)
	}
	if _, err := os.Stat(filepath.Join(out, "keep")); err != nil {
		t.Fatalf("existing file was removed without --force: %v", err)
	}
}

func TestCompileForceReplacesOutput(t *testing.T) {
	root := fixture(t)
	out := filepath.Join(t.TempDir(), "compiled")
	writeFile(t, filepath.Join(out, "stale"), "old\n")
	if code, _, stderr := runHC(t, "compile", "--root", root, "--output", out, "--force"); code != 0 {
		t.Fatalf("compile --force: %s", stderr)
	}
	if _, err := os.Stat(filepath.Join(out, "stale")); !os.IsNotExist(err) {
		t.Fatalf("stale output survived --force: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, compiledAgents)); err != nil {
		t.Fatalf("compiled agents.json missing: %v", err)
	}
}

func TestCompileRefusesOutputInsideAgents(t *testing.T) {
	root := fixture(t)
	code, _, stderr := runHC(t, "compile", "--root", root, "--output", filepath.Join(root, agentsDirectory, "compiled"))
	if code == 0 {
		t.Fatal("compile wrote inside the .agents source")
	}
	if !strings.Contains(stderr, agentsDirectory) {
		t.Fatalf("error does not name the source directory: %s", stderr)
	}
}

func readMachine(t *testing.T, root string) map[string]any {
	t.Helper()
	return readJSONFile(t, filepath.Join(root, agentsDirectory, machineFile))
}

func writeMachine(t *testing.T, root string, doc map[string]any) {
	t.Helper()
	writeJSONFile(t, filepath.Join(root, agentsDirectory, machineFile), doc)
}

func readJSONFile(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func writeJSONFile(t *testing.T, path string, doc map[string]any) {
	t.Helper()
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(append(raw, '\n')))
}

// treeDigest returns a sorted path -> sha256 listing, so a whole compiled tree
// can be compared without caring where it lives.
func treeDigest(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		lines = append(lines, filepath.ToSlash(rel)+" "+hex.EncodeToString(sum[:]))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func TestCompileKeepsTheScriptModeAndDigest(t *testing.T) {
	root := fixture(t)
	role := filepath.Join(root, agentsDirectory, rolesDirectory, "planner")
	for _, name := range []string{"environment.sh", "init.sh", "de-init.sh"} {
		path := filepath.Join(role, name)
		writeFile(t, path, "export LIFECYCLE_TEST=yes\n")
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(t.TempDir(), "compiled")
	if code, _, stderr := runHC(t, "compile", "--root", root, "--output", out); code != 0 {
		t.Fatalf("compile: %s", stderr)
	}
	compiled := filepath.Join(out, compiledPackets, "planner")
	manifest, err := packet.Load(compiled)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"environment.sh", "init.sh", "de-init.sh"} {
		data, err := os.ReadFile(filepath.Join(compiled, name))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		if got, ok := manifest.Digest(name); !ok || got != hex.EncodeToString(sum[:]) {
			t.Errorf("%s digest = %q, %v", name, got, ok)
		}
		info, err := os.Stat(filepath.Join(compiled, name))
		if err != nil || info.Mode().Perm() != 0o755 {
			t.Errorf("%s mode = %v, %v", name, info, err)
		}
	}
}

func TestCompileRefusesASyntaxErrorInAHook(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(root, agentsDirectory, rolesDirectory, "planner", "environment.sh")
	writeFile(t, path, "if then\n")
	if code, _, stderr := runHC(t, "compile", "--root", root, "--output", filepath.Join(t.TempDir(), "out")); code == 0 {
		t.Fatal("invalid Bash was accepted")
	} else if !strings.Contains(stderr, "environment.sh") {
		t.Fatalf("refusal does not name the script: %s", stderr)
	}
}

func TestCompileRefusesANonExecutableInit(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(root, agentsDirectory, rolesDirectory, "planner", "init.sh")
	writeFile(t, path, "exit 0\n")
	if code, _, stderr := runHC(t, "compile", "--root", root, "--output", filepath.Join(t.TempDir(), "out")); code == 0 {
		t.Fatal("non-executable init.sh was accepted")
	} else if !strings.Contains(stderr, "executable") {
		t.Fatalf("refusal does not name the mode: %s", stderr)
	}
}
