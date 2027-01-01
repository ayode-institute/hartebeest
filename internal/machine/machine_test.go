// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package machine

import (
	"errors"
	"strings"
	"testing"
)

const valid = `{
  "version": 2,
  "id": "fixture",
  "start": "triage",
  "states": {
    "triage":   {"agents": ["router"], "next": ["plan"], "exit": ["issue.selected"]},
    "plan":     {"agents": ["planner"], "next": ["build", "done"], "exit": ["plan.accepted"]},
    "build":    {"agents": ["implementer"], "next": ["plan", "done"], "exit": ["change.checkpointed"]},
    "done":     {"agents": ["router"], "next": [], "exit": ["delivered"]}
  },
  "terminalStates": ["done"],
  "maxVisits": 3
}`

func TestParseAcceptsAValidMachine(t *testing.T) {
	m, err := Parse([]byte(valid))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if m.ID != "fixture" || m.Start != "triage" {
		t.Fatalf("machine = %+v", m)
	}
	if len(m.Digest) != 64 {
		t.Fatalf("digest = %q; want 64 hex characters", m.Digest)
	}
}

// TestParseRefusalArms drives every refusal this package exists for. A guard that
// has only been observed passing is not evidence, so each arm renames its defect.
func TestParseRefusalArms(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		expect string
	}{
		{"unknown key", strings.Replace(valid, `"maxVisits"`, `"unknown": 1, "maxVisits"`, 1), "invalid JSON"},
		{"trailing content", valid + `{}`, "trailing content"},
		{"empty", "", "empty document"},
		{"version", strings.Replace(valid, `"version": 2`, `"version": 1`, 1), "version must be 2"},
		{"identifier", strings.Replace(valid, `"id": "fixture"`, `"id": "Fixture!"`, 1), "must match"},
		{"no states", `{"version":2,"id":"x","start":"a","states":{},"terminalStates":["a"],"maxVisits":1}`, "must not be empty"},
		{"undeclared start", strings.Replace(valid, `"start": "triage"`, `"start": "absent"`, 1), "not a declared state"},
		{"no maxVisits", strings.Replace(valid, `"maxVisits": 3`, `"maxVisits": 0`, 1), "at least 1"},
		{"no terminal", strings.Replace(valid, `"terminalStates": ["done"]`, `"terminalStates": []`, 1), "at least one state"},
		{"terminal undeclared", strings.Replace(valid, `"terminalStates": ["done"]`, `"terminalStates": ["closed"]`, 1), "not a declared state"},
		{"terminal repeats", strings.Replace(valid, `"terminalStates": ["done"]`, `"terminalStates": ["done", "done"]`, 1), "twice"},
		{"state admits nobody", strings.Replace(valid, `"agents": ["router"], "next": ["plan"]`, `"agents": [], "next": ["plan"]`, 1), "admits no agent"},
		{"agent repeats", strings.Replace(valid, `"agents": ["planner"]`, `"agents": ["planner", "planner"]`, 1), "repeats agent"},
		{"no exit evidence", strings.Replace(valid, `"exit": ["plan.accepted"]`, `"exit": []`, 1), "no exit evidence"},
		{"evidence repeats", strings.Replace(valid, `"exit": ["plan.accepted"]`, `"exit": ["plan.accepted", "plan.accepted"]`, 1), "repeats evidence"},
		{"terminal moves", strings.Replace(valid, `"next": [], "exit": ["delivered"]`, `"next": ["plan"], "exit": ["delivered"]`, 1), "declares transitions"},
		{"dead end", strings.Replace(valid, `"next": ["plan"], "exit": ["issue.selected"]`, `"next": [], "exit": ["issue.selected"]`, 1), "declares no transition"},
		{"undeclared target", strings.Replace(valid, `"next": ["plan"], "exit": ["issue.selected"]`, `"next": ["absent"], "exit": ["issue.selected"]`, 1), "undeclared state"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, err := Parse([]byte(test.body))
			if !errors.Is(err, ErrMachine) {
				t.Fatalf("Parse = %v; want ErrMachine", err)
			}
			if !strings.Contains(err.Error(), test.expect) {
				t.Fatalf("refusal = %v; want it to name %q", err, test.expect)
			}
		})
	}
}

// An exhaustion terminal must be a declared terminal state: a bound that exits
// into a non-terminal would only relocate the runaway.
func TestParseRefusesAnExhaustionTargetThatIsNotTerminal(t *testing.T) {
	document := `{"version":2,"id":"x","start":"a",
      "states":{
        "a":{"agents":["r"],"next":["b"],"exit":["e"]},
        "b":{"agents":["r"],"next":[],"exit":["f"]}},
      "terminalStates":["b"],"maxVisits":2,"onExhausted":"a"}`
	_, err := Parse([]byte(document))
	if !errors.Is(err, ErrMachine) || !strings.Contains(err.Error(), "onExhausted") {
		t.Fatalf("Parse = %v; want an onExhausted refusal", err)
	}
}

func TestParseRefusesAnUnreachableState(t *testing.T) {
	body := strings.Replace(valid, `"done":     {"agents": ["router"], "next": [], "exit": ["delivered"]}`,
		`"done":     {"agents": ["router"], "next": [], "exit": ["delivered"]},
    "island":   {"agents": ["router"], "next": ["done"], "exit": ["x"]}`, 1)
	_, err := Parse([]byte(body))
	if !errors.Is(err, ErrMachine) || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("Parse = %v; want an unreachable-state refusal", err)
	}
}

func TestParseRefusesADeadEnd(t *testing.T) {
	// Every state is reachable and a terminal is reachable, but `loop` can only
	// ever return to itself: a route that enters it never completes.
	body := `{
  "version": 2, "id": "fixture", "start": "s",
  "states": {
    "s":    {"agents": ["router"], "next": ["t", "loop"], "exit": ["x"]},
    "t":    {"agents": ["router"], "next": [], "exit": ["y"]},
    "loop": {"agents": ["router"], "next": ["loop"], "exit": ["z"]}
  },
  "terminalStates": ["t"], "maxVisits": 2
}`
	_, err := Parse([]byte(body))
	if !errors.Is(err, ErrMachine) || !strings.Contains(err.Error(), "cannot reach a terminal") {
		t.Fatalf("Parse = %v; want a dead-end refusal", err)
	}
}

func TestDigestIsOfTheAcceptedBytes(t *testing.T) {
	first, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	second, err := Parse([]byte(valid + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if first.Digest == second.Digest {
		t.Fatal("a document and its byte-different twin share a digest")
	}
}

func TestParseAcceptsDeclarativeEvidenceRequirements(t *testing.T) {
	document := `{"version":2,"id":"evidence-requirements","start":"build",
      "states":{
        "build":{"agents":["builder"],"next":[{"to":"review","requires":[
          {"condition":"reviewer:P1","check":"evidence","evidence":"change.built","field":"status","equals":"built"},
          {"condition":"reviewer:P1","check":"evidence","evidence":"change.built","field":"head","matchesHead":true},
          {"condition":"reviewer:P1","check":"evidence","evidence":"change.built","field":"head","matchesEvidence":"change.checkpointed","matchesField":"checkpoint"},
          {"condition":"reviewer:P1","check":"evidence","evidence":"change.built","arrayField":"executions","field":"success","equals":true}
        ]}],"exit":["change.built","change.checkpointed"]},
        "review":{"agents":["reviewer"],"next":[],"exit":["review.verdict"]}
      },"terminalStates":["review"],"maxVisits":2}`
	if _, err := Parse([]byte(document)); err != nil {
		t.Fatalf("Parse declarative evidence requirements: %v", err)
	}
	refusal := []struct {
		name   string
		body   string
		expect string
	}{
		{"missing assertion", strings.Replace(document, `,"equals":"built"`, ``, 1), "exactly one"},
		{"two assertions", strings.Replace(document, `,"equals":"built"`, `,"equals":"built","matchesHead":true`, 1), "exactly one"},
		{"array with head", strings.Replace(document, `,"arrayField":"executions","field":"success","equals":true`, `,"arrayField":"executions","field":"head","matchesHead":true`, 1), "arrayField"},
		{"undeclared evidence", strings.Replace(document, `"evidence":"change.built"`, `"evidence":"absent.evidence"`, 1), "no state declares"},
		{"evidence fields on other check", strings.Replace(document, `"check":"evidence","evidence":"change.built","field":"status","equals":"built"`, `"check":"checkout-present","evidence":"change.built"`, 1), "evidence assertion fields"},
	}
	for _, test := range refusal {
		t.Run(test.name, func(t *testing.T) {
			_, err := Parse([]byte(test.body))
			if !errors.Is(err, ErrMachine) || !strings.Contains(err.Error(), test.expect) {
				t.Fatalf("Parse = %v; want a refusal naming %q", err, test.expect)
			}
		})
	}
}

func TestParseAcceptsADeclaredHeadAdvancingState(t *testing.T) {
	m, err := Parse([]byte(valid))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if m.States["build"].MayAdvanceHead {
		t.Fatal("fixture declared build mayAdvanceHead unexpectedly")
	}
	document := strings.Replace(valid, `"build":    {"agents": ["implementer"],`, `"build":    {"agents": ["implementer"], "mayAdvanceHead": true,`, 1)
	m, err = Parse([]byte(document))
	if err != nil {
		t.Fatalf("Parse with mayAdvanceHead: %v", err)
	}
	if !m.States["build"].MayAdvanceHead {
		t.Fatal("mayAdvanceHead was not retained")
	}
}

// A state may declare a convergence guard, but only over evidence it produces
// and a route the machine declares. The policy is a machine fact, not a name
// convention the router applies to every evidence artifact.
func TestConvergencePolicyIsValidated(t *testing.T) {
	policy := `"convergence":{"evidence":"plan.accepted","findings":"findings","id":"id","after":2,"route":"done"}`
	fingerprint := `"convergence":{"evidence":"plan.accepted","findings":"findings","fingerprint":["class","scope"],"after":2,"route":"done"}`
	withPolicy := func(value string) []byte {
		return []byte(strings.Replace(valid, `"exit": ["plan.accepted"]`, `"exit": ["plan.accepted"], `+value, 1))
	}
	for name, accepted := range map[string]string{
		"id policy":          policy,
		"fingerprint policy": fingerprint,
	} {
		t.Run("accepts "+name, func(t *testing.T) {
			if _, err := Parse(withPolicy(accepted)); err != nil {
				t.Fatalf("valid convergence policy refused: %v", err)
			}
		})
	}
	for name, replacement := range map[string]string{
		"wrong evidence":           strings.Replace(policy, `"evidence":"plan.accepted"`, `"evidence":"delivered"`, 1),
		"no findings":              strings.Replace(policy, `"findings":"findings"`, `"findings":""`, 1),
		"no identity":              strings.Replace(policy, `,"id":"id"`, ``, 1),
		"both identities":          strings.Replace(policy, `"id":"id"`, `"id":"id","fingerprint":["class"]`, 1),
		"empty fingerprint member": strings.Replace(fingerprint, `["class","scope"]`, `["class",""]`, 1),
		"blank fingerprint member": strings.Replace(fingerprint, `["class","scope"]`, `["class","  "]`, 1),
		"duplicate fingerprint":    strings.Replace(fingerprint, `["class","scope"]`, `["class","class"]`, 1),
		"short after":              strings.Replace(policy, `"after":2`, `"after":1`, 1),
		"unknown route":            strings.Replace(policy, `"route":"done"`, `"route":"absent"`, 1),
		"self route":               strings.Replace(policy, `"route":"done"`, `"route":"plan"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(withPolicy(replacement)); !errors.Is(err, ErrMachine) {
				t.Fatalf("policy = %q accepted or wrong error: %v", replacement, err)
			}
		})
	}
}

// A state in a cycle that also has a path to a terminal still ends; a cycle is
// not a dead end merely because the walk can revisit it.
func TestAReachableCycleWithATerminalExitIsValid(t *testing.T) {
	body := `{
      "version": 2, "id": "cycle", "start": "reviewed",
      "states": {
        "reviewed": {"agents": ["router"], "next": ["fixing", "done"], "exit": ["reviewed.verdict"]},
        "fixing":   {"agents": ["implementer"], "next": ["reviewed"], "exit": ["fixing.done"]},
        "done":     {"agents": ["router"], "next": [], "exit": ["done.record"]}
      },
      "terminalStates": ["done"], "maxVisits": 6
    }`
	if _, err := Parse([]byte(body)); err != nil {
		t.Fatalf("a cycle with a terminal exit was refused: %v", err)
	}
}

// A cycle with no exit anywhere is still a dead end.
func TestAnUnescapableCycleIsRefused(t *testing.T) {
	body := `{
      "version": 2, "id": "dead-cycle", "start": "start",
      "states": {
        "start":  {"agents": ["router"], "next": ["a", "done"], "exit": ["start.record"]},
        "a":      {"agents": ["router"], "next": ["b"], "exit": ["a.record"]},
        "b":      {"agents": ["router"], "next": ["a"], "exit": ["b.record"]},
        "done":   {"agents": ["router"], "next": [], "exit": ["done.record"]}
      },
      "terminalStates": ["done"], "maxVisits": 6
    }`
	_, err := Parse([]byte(body))
	if !errors.Is(err, ErrMachine) || !strings.Contains(err.Error(), "cannot reach a terminal") {
		t.Fatalf("an unescapable cycle = %v", err)
	}
}

// The exit list says which artifacts must exist; the evidence shape says what
// they must contain. A shape that names evidence the exit list does not require,
// or a type the validator cannot check, is a machine defect and refuses.
func TestEvidenceShapeDeclarations(t *testing.T) {
	good := State{Exit: []string{"a.opened"}, Evidence: map[string]map[string]string{"a.opened": {"opened": "boolean"}}}
	if err := validateEvidenceShape("s", good); err != nil {
		t.Fatalf("a declared shape was refused: %v", err)
	}
	undeclared := State{Exit: []string{"a.opened"}, Evidence: map[string]map[string]string{"other": {"x": "boolean"}}}
	if err := validateEvidenceShape("s", undeclared); err == nil {
		t.Fatal("a shape for evidence outside the exit list was accepted")
	}
	integer := State{Exit: []string{"a.opened"}, Evidence: map[string]map[string]string{"a.opened": {"count": "integer"}}}
	if err := validateEvidenceShape("s", integer); err != nil {
		t.Fatalf("an integer evidence field was refused: %v", err)
	}
	unknownType := State{Exit: []string{"a.opened"}, Evidence: map[string]map[string]string{"a.opened": {"opened": "bool"}}}
	if err := validateEvidenceShape("s", unknownType); err == nil {
		t.Fatal("an unchecked type name was accepted")
	}
}

func TestStepBudgetsAreParsedAndValidated(t *testing.T) {
	document := strings.Replace(valid, `"maxVisits": 3`, `"budgets": {
    "planning-visits": {"targetStep": "plan", "limit": 4, "description": "planning visits", "waivable": true}
  }, "maxVisits": 3`, 1)
	m, err := Parse([]byte(document))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	budget, ok := m.Budgets["planning-visits"]
	if !ok || budget.TargetStep != "plan" || budget.Limit != 4 || budget.Description != "planning visits" || !budget.Waivable {
		t.Fatalf("budget = %+v, ok = %v", budget, ok)
	}
	cases := []struct {
		name   string
		body   string
		expect string
	}{
		{"missing target step", strings.Replace(valid, `"maxVisits": 3`, `"budgets": {"b": {"limit": 2}}, "maxVisits": 3`, 1), "names no targetStep"},
		{"undeclared target step", strings.Replace(valid, `"maxVisits": 3`, `"budgets": {"b": {"targetStep": "ghost", "limit": 2}}, "maxVisits": 3`, 1), "not a declared state"},
		{"zero limit", strings.Replace(valid, `"maxVisits": 3`, `"budgets": {"b": {"targetStep": "plan", "limit": 0}}, "maxVisits": 3`, 1), "at least 1"},
		{"undeclared budget reference", strings.Replace(valid, `"next": ["plan"], "exit": ["issue.selected"]`, `"next": [{"to": "plan", "requires": [{"condition": "P1", "check": "budget:missing"}]}], "exit": ["issue.selected"]`, 1), "undeclared budget"},
		{"shared exit evidence", strings.Replace(valid, `"exit": ["change.checkpointed"]`, `"exit": ["plan.accepted"]`, 1), "shares exit evidence"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if test.name == "shared exit evidence" {
				test.body = strings.Replace(test.body, `"maxVisits": 3`, `"budgets": {"b": {"targetStep": "plan", "limit": 2}}, "maxVisits": 3`, 1)
			}
			_, err := Parse([]byte(test.body))
			if !errors.Is(err, ErrMachine) {
				t.Fatalf("Parse = %v; want ErrMachine", err)
			}
			if !strings.Contains(err.Error(), test.expect) {
				t.Fatalf("refusal = %v; want it to name %q", err, test.expect)
			}
		})
	}
}
