// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/route"
	"github.com/ayode-institute/hartebeest/internal/router"
)

// A reviewer produced a correct verdict — `request_changes`, routing "revise",
// eight findings — nested under `verdict`. The router reads the field at the top
// level of the artifact, found nothing, and the route stopped after two hours of
// work. The edge conditions were printed; the artifact's own contract was not.
func TestStepPromptStatesWhatTheRouterReads(t *testing.T) {
	state := machine.State{
		Agents: []string{"agent-plan-reviewer"},
		Exit:   []string{"plan-review.verdict"},
		Next: []machine.Edge{
			{To: "implemented", When: []machine.Guard{{Evidence: "plan-review.verdict", Field: "routing", Equals: json.RawMessage(`"approve"`)}}},
			{To: "planned", When: []machine.Guard{{Evidence: "plan-review.verdict", Field: "routing", Equals: json.RawMessage(`"revise"`)}}},
		},
	}
	document := &machine.Machine{States: map[string]machine.State{
		"plan-reviewed": state,
		"implemented":   {Agents: []string{"agent-implementation"}},
		"planned":       {Agents: []string{"agent-planning"}},
	}}
	prompt := string(stepPrompt("plan-reviewed-1", "plan-reviewed",
		route.Step{Agent: "agent-plan-reviewer", Objective: "review the plan"}, state, document,
		router.Env{}, "/tmp/instance", "", "", nil, nil, nil, ""))

	for _, want := range []string{
		"What the router reads from your artifacts",
		"**top level**",
		"`plan-review.verdict` → `routing` (top level)",
		"`\"approve\"` → implemented",
		"`\"revise\"` → planned",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the prompt does not state %q:\n%s", want, prompt)
		}
	}
}

// A state whose edges carry no guards has nothing to contract about; an empty
// heading would be noise in every such prompt.
func TestStepPromptNamesTheAcceptedPlan(t *testing.T) {
	state := machine.State{Agents: []string{"agent-feature-reviewer"}, Exit: []string{"feature-review.verdict"}, Next: []machine.Edge{{To: "api-checked"}}}
	document := &machine.Machine{States: map[string]machine.State{
		"feature-reviewed": state,
		"api-checked":      {Agents: []string{"agent-delivery"}},
	}}
	env := router.Env{History: []router.Evidence{
		{Name: "plan.accepted", Path: "/run/planned-1/plan.accepted"},
		{Name: "plan.accepted", Path: "/run/planned-2/plan.accepted"},
	}}
	prompt := string(stepPrompt("feature-reviewed-1", "feature-reviewed",
		route.Step{Agent: "agent-feature-reviewer", Objective: "review the change"}, state, document,
		env, "/tmp/instance", "", "", nil, nil, nil, ""))
	if !strings.Contains(prompt, "/run/planned-2/plan.accepted") {
		t.Fatalf("the prompt does not name the newest accepted plan:\n%s", prompt)
	}
	if strings.Contains(prompt, "/run/planned-1/plan.accepted") {
		t.Fatalf("the prompt names the superseded plan:\n%s", prompt)
	}
}

// A state whose edges carry no guards has nothing to contract about; an empty
// heading would be noise in every such prompt.
func TestStepPromptOmitsTheContractWithoutGuards(t *testing.T) {
	state := machine.State{Agents: []string{"agent-implementation"}, Exit: []string{"change.checkpointed"}, Next: []machine.Edge{{To: "feature-reviewed"}}}
	document := &machine.Machine{States: map[string]machine.State{
		"implemented":      state,
		"feature-reviewed": {Agents: []string{"agent-feature-reviewer"}},
	}}
	prompt := string(stepPrompt("implemented-1", "implemented",
		route.Step{Agent: "agent-implementation", Objective: "implement"}, state, document,
		router.Env{}, "/tmp/instance", "", "", nil, nil, nil, ""))
	if strings.Contains(prompt, "What the router reads from your artifacts") {
		t.Fatalf("an unguarded state rendered a contract:\n%s", prompt)
	}
}

// The dispatcher chooses the disposition. A spent declared budget must be
// visible in its prompt before it chooses, because the router enforces it only
// at entry and a shut door stops the route instead of re-routing it.
func TestStepPromptShowsAShutGateBeforeTheChoice(t *testing.T) {
	state := machine.State{
		Agents: []string{"dispatcher"}, Exit: []string{"findings.disposed"},
		Next: []machine.Edge{{To: "planned", Requires: []machine.Requirement{
			{Condition: "agent-planning:P5", Check: "budget:planning-visits"},
		}}},
	}
	document := &machine.Machine{
		States: map[string]machine.State{
			"disposition": state,
			"planning":    {Agents: []string{"agent-planning"}, Exit: []string{"plan.accepted"}},
			"planned":     {Agents: []string{"agent-planning"}},
		},
		Budgets: map[string]machine.Budget{
			"planning-visits": {TargetStep: "planning", Limit: 4, Description: "planning visits"},
		},
	}
	spent := make([]router.Evidence, 4)
	for index := range spent {
		spent[index] = router.Evidence{Name: "plan.accepted"}
	}
	prompt := string(stepPrompt("disposition-1", "disposition",
		route.Step{Agent: "dispatcher", Objective: "dispose"}, state, document,
		router.Env{History: spent}, "/tmp/instance", "", "", nil, nil, nil, ""))
	if !strings.Contains(prompt, "gate SHUT") || !strings.Contains(prompt, `budget "planning-visits" exhausted`) {
		t.Fatalf("the prompt hides a shut gate:\n%s", prompt)
	}
	fresh := string(stepPrompt("disposition-1", "disposition",
		route.Step{Agent: "dispatcher", Objective: "dispose"}, state, document,
		router.Env{History: []router.Evidence{{Name: "plan.accepted"}}}, "/tmp/instance", "", "", nil, nil, nil, ""))
	if !strings.Contains(fresh, "gate OPEN") {
		t.Fatalf("the prompt hides an open gate:\n%s", fresh)
	}
}

func TestStepPromptDefersPlanCheckAndNamesTheOnlyAuthority(t *testing.T) {
	state := machine.State{
		Agents: []string{"planner"}, Exit: []string{"plan.accepted"},
		Next: []machine.Edge{{To: "implemented", Requires: []machine.Requirement{{Condition: "P-check", Check: "plan-check"}}}},
	}
	document := &machine.Machine{States: map[string]machine.State{
		"planned": state, "implemented": {Agents: []string{"implementer"}},
	}}
	prompt := string(stepPrompt("planned-1", "planned", route.Step{Agent: "planner", Objective: "plan"}, state, document,
		router.Env{}, "/tmp/instance", "", "", nil, nil, nil, ""))
	for _, want := range []string{
		"gate DEFERRED", "final plan.accepted", "steps/<step>/plan-check.result.json",
		"plan-check.log and events.log PASS lines are advisory only", "never satisfy",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("plan-check prompt does not state %q:\n%s", want, prompt)
		}
	}
}

// A step with a frozen selection is told exactly what to run and what its
// evidence must cite; the step does not choose the selection.
func TestStepPromptRendersTheFrozenSelection(t *testing.T) {
	state := machine.State{Agents: []string{"agent-delivery"}, Exit: []string{"api-check.json"}, Next: []machine.Edge{{To: "done"}}}
	document := &machine.Machine{States: map[string]machine.State{"api-checked": state, "done": {Agents: []string{"agent-delivery"}}}}
	spec := &route.StepSpec{
		Kind: route.StepSpecKind, Suites: []string{"10-things.yaml"}, Scenarios: []string{"10-things.yaml#things list"},
		DerivedFrom: route.StepSpecDerivedFrom{Routes: []string{"GET /v2/things"}},
	}
	spec.Digest = route.StepSpecDigest(spec)
	prompt := string(stepPrompt("api-checked-1", "api-checked",
		route.Step{Agent: "agent-delivery", Objective: "run the surface", Spec: spec}, state, document,
		router.Env{}, "/tmp/instance", "", "", nil, nil, nil, ""))
	for _, want := range []string{"Frozen api-check selection", spec.Digest, "10-things.yaml", "10-things.yaml#things list", "selectionDigest"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the step prompt does not carry %q", want)
		}
	}
}

// A guard's value is RAW JSON: a boolean guard must render `true`, never
// `"true"`. #8426's api-checked agent copied the quoted form into its evidence
// and the route stopped on the declared boolean shape.
func TestPromptRendersBooleanGuardsUnquoted(t *testing.T) {
	state := machine.State{
		Agents:   []string{"agent-delivery"},
		Exit:     []string{"api-check.passed"},
		Evidence: map[string]map[string]string{"api-check.passed": {"passed": "boolean", "waived": "boolean"}},
		Next: []machine.Edge{
			{To: "check-alpha", When: []machine.Guard{{Evidence: "api-check.passed", Field: "passed", Equals: json.RawMessage(`true`)}}},
			{To: "disposition", When: []machine.Guard{{Evidence: "api-check.passed", Field: "passed", Equals: json.RawMessage(`false`)}}},
		},
	}
	document := &machine.Machine{States: map[string]machine.State{
		"api-checked": state,
		"check-alpha": {Agents: []string{"agent-delivery"}},
		"disposition": {Agents: []string{"dispatcher"}},
	}}
	prompt := string(stepPrompt("api-checked-1", "api-checked",
		route.Step{Agent: "agent-delivery", Objective: "run the BVT"}, state, document,
		router.Env{}, "/tmp/instance", "", "", nil, nil, nil, ""))
	if !strings.Contains(prompt, "`true` (boolean)") || !strings.Contains(prompt, "`false` (boolean)") {
		t.Fatalf("the boolean guard values are not rendered as booleans:\n%s", prompt)
	}
	if strings.Contains(prompt, "`\"true\"`") {
		t.Fatal("the boolean guard rendered as a quoted string")
	}
}
