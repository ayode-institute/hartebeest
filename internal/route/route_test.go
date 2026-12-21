// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package route

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

// The fixture machine branches on a verdict: a plan can be approved, sent back
// for revision, or abandoned. A route over it is a graph, not a walk.
const machineDocument = `{
  "version": 2,
  "id": "fixture",
  "start": "triage",
  "states": {
    "triage": {"agents": ["router"], "next": ["plan"], "exit": ["issue.selected"]},
    "plan": {
      "agents": ["planner"],
      "next": [
        {"to": "build", "when": [{"evidence": "plan.accepted", "field": "verdict", "equals": "approve"}]},
        {"to": "plan",  "when": [{"evidence": "plan.accepted", "field": "verdict", "equals": "revise"}]},
        {"to": "done",  "when": [{"evidence": "plan.accepted", "field": "verdict", "equals": "abandon"}]}
      ],
      "exit": ["plan.accepted"]
    },
    "build": {"agents": ["implementer"], "next": ["done"], "exit": ["change.checkpointed"]},
    "done":  {"agents": ["router"], "next": [], "exit": ["delivered"]}
  },
  "terminalStates": ["done"],
  "maxVisits": 3
}`

func fixture(t *testing.T) (*machine.Machine, string) {
	t.Helper()
	m, err := machine.Parse([]byte(machineDocument))
	if err != nil {
		t.Fatalf("machine fixture: %v", err)
	}
	body := `{
  "version": 2,
  "prompt": "Resolve issue #1",
  "machine": {"id": "fixture", "version": 2, "sha256": "` + m.Digest + `"},
  "entry": "triage",
  "steps": {
    "triage": {"agent": "router", "objective": "Confirm the issue"},
    "plan": {"agent": "planner", "objective": "Plan the change"},
    "build": {"agent": "implementer", "objective": "Make the change"},
    "done": {"agent": "router", "objective": "Close the loop"}
  },
  "edges": ["triage->plan", "plan->build", "plan->plan", "plan->done", "build->done"],
  "terminal": ["done"],
  "rationale": "The plan's verdict decides whether the build starts."
}`
	return m, body
}

func TestParseAcceptsAGraph(t *testing.T) {
	m, body := fixture(t)
	r, err := Parse([]byte(body), m, Options{
		Agents:       []string{"router", "planner", "implementer"},
		SpecialAgent: "orchestrator", Prompt: "Resolve issue #1",
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(r.Steps) != 4 || r.Entry != "triage" {
		t.Fatalf("route = %+v", r)
	}
	if !r.DeclaresEdge("plan", "plan") {
		t.Fatal("the revision edge was dropped")
	}
	if len(r.Digest) != 64 {
		t.Fatalf("digest = %q", r.Digest)
	}
}

func TestParseRefusalArms(t *testing.T) {
	m, base := fixture(t)
	options := Options{Agents: []string{"router", "planner", "implementer", "orchestrator"},
		SpecialAgent: "orchestrator", Prompt: "Resolve issue #1"}
	cases := []struct {
		name   string
		mutate func(string) string
		expect string
	}{
		{"unknown key", func(s string) string { return strings.Replace(s, `"rationale"`, `"extra": 1, "rationale"`, 1) }, "invalid JSON"},
		{"trailing content", func(s string) string { return s + `{}` }, "trailing content"},
		{"empty", func(s string) string { return "" }, "empty document"},
		{"linear route", func(s string) string { return strings.Replace(s, `"version": 2`, `"version": 1`, 1) }, "R1"},
		{"machine id", func(s string) string { return strings.Replace(s, `"id": "fixture"`, `"id": "other"`, 1) }, "R2"},
		{"machine digest", func(s string) string {
			return strings.Replace(s, m.Digest, strings.Repeat("0", 64), 1)
		}, "R2"},
		{"no steps", func(s string) string {
			return `{"version":2,"prompt":"Resolve issue #1","machine":{"id":"fixture","version":2,"sha256":"` +
				m.Digest + `"},"entry":"triage","steps":{},"edges":[],"rationale":"x"}`
		}, "R3"},
		{"wrong entry", func(s string) string { return strings.Replace(s, `"entry": "triage"`, `"entry": "plan"`, 1) }, "R3"},
		{"undeclared state", func(s string) string {
			return strings.Replace(s, `"done": {"agent": "router"`, `"closed": {"agent": "router"`, 1)
		}, "R3"},
		{"agent not admitted", func(s string) string {
			return strings.Replace(s, `"plan": {"agent": "planner"`, `"plan": {"agent": "router"`, 1)
		}, "R4"},
		{"agent undefined", func(s string) string {
			return strings.Replace(s, `"plan": {"agent": "planner"`, `"plan": {"agent": "ghost"`, 1)
		}, "R4"},
		{"special agent executes", func(s string) string {
			return strings.Replace(s, `"triage": {"agent": "router"`, `"triage": {"agent": "orchestrator"`, 1)
		}, "R4"},
		{"empty objective", func(s string) string {
			return strings.Replace(s, `"objective": "Plan the change"`, `"objective": "  "`, 1)
		}, "R4"},
		{"invented edge", func(s string) string {
			return strings.Replace(s, `"build->done"`, `"build->done", "build->plan"`, 1)
		}, "R5"},
		{"missing step", func(s string) string {
			return strings.Replace(s, `"build": {"agent": "implementer", "objective": "Make the change"},`, ``, 1)
		}, "R5"},
		{"duplicate edge", func(s string) string {
			return strings.Replace(s, `"build->done"`, `"build->done", "build->done"`, 1)
		}, "R5"},
		{"terminal not of the machine", func(s string) string {
			return strings.Replace(s, `"terminal": ["done"]`, `"terminal": ["plan"]`, 1)
		}, "R6"},
		{"prompt mismatch", func(s string) string { return strings.Replace(s, `"Resolve issue #1"`, `"Resolve issue #2"`, 1) }, "R8"},
		{"empty rationale", func(s string) string {
			return strings.Replace(s, `"The plan's verdict decides whether the build starts."`, `""`, 1)
		}, "rationale"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, err := Parse([]byte(test.mutate(base)), m, options)
			if !errors.Is(err, ErrRoute) {
				t.Fatalf("Parse = %v; want ErrRoute", err)
			}
			if !strings.Contains(err.Error(), test.expect) {
				t.Fatalf("refusal = %v; want it to name %q", err, test.expect)
			}
		})
	}
}

// The route's SHAPE is the class statement: a plan that will not be revised drops
// the revision loop, and that is admitted — the plan review sees the absence.
func TestParseAdmitsTheShapeWithoutItsRevisionLoop(t *testing.T) {
	m, body := fixture(t)
	without := strings.Replace(body, `"plan->plan", `, ``, 1)
	if _, err := Parse([]byte(without), m, Options{
		Agents: []string{"router", "planner", "implementer"}, SpecialAgent: "orchestrator",
		Prompt: "Resolve issue #1",
	}); err != nil {
		t.Fatalf("a route that drops its revision loop was refused: %v", err)
	}
}

// A graph whose only edges loop cannot end, and a route that claims it can is
// refused: the walk must be able to reach a terminal state.
// A route is the subgraph this change will traverse: omitting a branch is legal,
// because the plan is made for one class of change. What is not legal is a route
// that cannot end.
func TestParseRefusesASubgraphThatCannotEnd(t *testing.T) {
	m, _ := fixture(t)
	doc := `{
  "version": 2, "prompt": "Resolve issue #1",
  "machine": {"id": "fixture", "version": 2, "sha256": "` + m.Digest + `"},
  "entry": "triage",
  "steps": {
    "triage": {"agent": "router", "objective": "x"},
    "plan": {"agent": "planner", "objective": "x"}
  },
  "edges": ["triage->plan", "plan->plan"],
  "terminal": ["done"], "rationale": "x"
}`
	if _, err := Parse([]byte(doc), m, Options{}); err == nil {
		t.Fatal("a route that cannot reach a terminal was accepted")
	}

	// Omitting the `build` branch while keeping a path to `done` is the normal
	// shape now: the plan carries one class of change and says so by its shape.
	ok := `{
  "version": 2, "prompt": "Resolve issue #1",
  "machine": {"id": "fixture", "version": 2, "sha256": "` + m.Digest + `"},
  "entry": "triage",
  "steps": {
    "triage": {"agent": "router", "objective": "x"},
    "plan": {"agent": "planner", "objective": "x"},
    "done": {"agent": "router", "objective": "x"}
  },
  "edges": ["triage->plan", "plan->done"],
  "terminal": ["done"], "rationale": "x"
}`
	if _, err := Parse([]byte(ok), m, Options{}); err != nil {
		t.Fatalf("a plan-specific subgraph was refused: %v", err)
	}
}

func TestParseRefusesMoreThanSixtyFourStates(t *testing.T) {
	var states []string
	var edges []string
	var steps []string
	limit := 70
	for index := 0; index < limit; index++ {
		name := fmt.Sprintf("s%02d", index)
		next := `[]`
		if index+1 < limit {
			next = fmt.Sprintf(`["s%02d"]`, index+1)
			edges = append(edges, fmt.Sprintf(`"s%02d->s%02d"`, index, index+1))
		}
		states = append(states, fmt.Sprintf(`%q: {"agents": ["router"], "next": %s, "exit": ["e"]}`, name, next))
		steps = append(steps, fmt.Sprintf(`%q: {"agent": "router", "objective": "x"}`, name))
	}
	machineBody := `{"version":2,"id":"wide","start":"s00","states":{` + strings.Join(states, ",") +
		`},"terminalStates":["s` + fmt.Sprintf("%02d", limit-1) + `"],"maxVisits":1}`
	m, err := machine.Parse([]byte(machineBody))
	if err != nil {
		t.Fatalf("machine fixture: %v", err)
	}
	body := `{"version":2,"prompt":"p","machine":{"id":"wide","version":2,"sha256":"` + m.Digest +
		`"},"entry":"s00","steps":{` + strings.Join(steps, ",") + `},"edges":[` + strings.Join(edges, ",") + `],"rationale":"x"}`
	_, err = Parse([]byte(body), m, Options{})
	if !errors.Is(err, ErrRoute) || !strings.Contains(err.Error(), "R9") {
		t.Fatalf("Parse = %v; want an R9 state-count refusal", err)
	}
}

// A step may declare the MCP servers it requires, and every name must be inside
// the subset its agent is permitted. The declaration is what a launcher acts on,
// so an unchecked name is refused rather than trusted.
func TestParseChecksDeclaredMCPServers(t *testing.T) {
	m, base := fixture(t)
	declared := strings.Replace(base,
		`"build": {"agent": "implementer", "objective": "Make the change"}`,
		`"build": {"agent": "implementer", "objective": "Make the change", "mcp": ["api-check"]}`, 1)
	agents := []string{"router", "planner", "implementer"}
	permitted := map[string][]string{"implementer": {"api-check"}}

	if _, err := Parse([]byte(declared), m, Options{Agents: agents, MCP: permitted}); err != nil {
		t.Fatalf("a permitted declaration was refused: %v", err)
	}
	if _, err := Parse([]byte(declared), m, Options{Agents: agents}); err == nil ||
		!strings.Contains(err.Error(), "supplies no permitted sets") {
		t.Fatalf("an unchecked declaration was accepted: %v", err)
	}
	if _, err := Parse([]byte(declared), m, Options{Agents: agents, MCP: map[string][]string{"implementer": {"ops-console"}}}); err == nil ||
		!strings.Contains(err.Error(), "not permitted") {
		t.Fatalf("a server outside the agent's subset was accepted: %v", err)
	}
	twice := strings.Replace(declared, `"mcp": ["api-check"]`, `"mcp": ["api-check", "api-check"]`, 1)
	if _, err := Parse([]byte(twice), m, Options{Agents: agents, MCP: permitted}); err == nil ||
		!strings.Contains(err.Error(), "twice") {
		t.Fatalf("a repeated declaration was accepted: %v", err)
	}
}
