// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package machine

import (
	"strings"
	"testing"
)

const holdingMachine = `{
  "version": 2,
  "id": "holding-fixture",
  "start": "work",
  "states": {
    "work": {"agents": ["a"], "next": ["disposition", "closed"], "exit": ["work.record"]},
    "disposition": {"agents": ["a"], "next": ["work", "closed"], "exit": ["work.disposition"]},
    "closed": {"agents": ["a"], "next": [], "exit": ["route.closed"]}
  },
  "terminalStates": ["closed"],
  "holdingStates": ["disposition"],
  "maxVisits": 2,
  "onExhausted": "disposition"
}`

func TestMachineDeclaresWorkHoldingAndTerminalKinds(t *testing.T) {
	m, err := Parse([]byte(holdingMachine))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	for state, want := range map[string]string{
		"work":        StateKindWork,
		"disposition": StateKindHolding,
		"closed":      StateKindTerminal,
	} {
		got, err := m.StateKind(state)
		if err != nil || got != want {
			t.Fatalf("%s kind = %q err=%v, want %q", state, got, err, want)
		}
	}
	if !m.IsHolding("disposition") || m.IsTerminal("disposition") {
		t.Fatal("disposition is not a holding-only state")
	}
	if !m.IsTerminal("closed") || m.IsHolding("closed") {
		t.Fatal("closed is not a terminal-only state")
	}
}

func TestMachineRefusesAnOnExhaustedTerminal(t *testing.T) {
	body := strings.Replace(holdingMachine, `"onExhausted": "disposition"`, `"onExhausted": "closed"`, 1)
	if _, err := Parse([]byte(body)); err == nil || !strings.Contains(err.Error(), "onExhausted") {
		t.Fatalf("onExhausted terminal = %v, want a refusal", err)
	}
}

func TestMachineRefusesOverlappingTerminalAndHolding(t *testing.T) {
	body := strings.Replace(holdingMachine, `"holdingStates": ["disposition"]`, `"holdingStates": ["disposition", "closed"]`, 1)
	if _, err := Parse([]byte(body)); err == nil || !strings.Contains(err.Error(), "both holding and terminal") {
		t.Fatalf("overlap = %v, want a refusal", err)
	}
}
