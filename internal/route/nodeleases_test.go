// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package route

import (
	"strings"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

const spanMachine = `{
  "version": 2,
  "id": "span-fixture",
  "start": "build",
  "states": {
    "build": {"agents": ["builder"], "next": ["test"], "exit": ["change.checkpointed"]},
    "test":  {"agents": ["tester"],  "next": ["merge"], "exit": ["verified"]},
    "merge": {"agents": ["merger"],  "next": [], "exit": ["merged"]}
  },
  "terminalStates": ["merge"],
  "maxVisits": 3
}`

func spanRoute(t *testing.T, spans []NodeLease, edges []string) (*machine.Machine, *Route) {
	t.Helper()
	m, err := machine.Parse([]byte(spanMachine))
	if err != nil {
		t.Fatalf("machine fixture: %v", err)
	}
	return m, &Route{Version: 2, Prompt: "go", Entry: "build", Terminal: []string{"merge"},
		Steps: map[string]Step{
			"build": {Agent: "builder", Objective: "build"},
			"test":  {Agent: "tester", Objective: "test"},
			"merge": {Agent: "merger", Objective: "merge"},
		},
		Edges:      edges,
		NodeLeases: spans,
		Machine:    MachineRef{ID: m.ID, Version: m.Version, SHA256: m.Digest},
		Rationale:  "x"}
}

// L..R with a node between: the key is held from build's entry to test's exit, so
// the intervening node holds nothing itself and simply outlives the lease.
func TestSpanCoversInterveningNodesWithoutTheirRequiringIt(t *testing.T) {
	m, r := spanRoute(t, []NodeLease{{FromNode: "build", ThroughNode: "test", Leases: []string{"build:global"}}},
		[]string{"build->test", "test->merge"})
	if err := r.validate(m, Options{Agents: []string{"builder", "tester", "merger"}, SpecialAgent: "planner",
		Prompt: "go", Leases: map[string][]string{"builder": {"build:global"}}}); err != nil {
		t.Fatalf("a build..test span was refused: %v", err)
	}

	states := []SpanState{SpanUnopened}
	r.AdvanceSpans(states, "build")
	if keys := r.NodeLeaseKeys(states); len(keys) != 1 {
		t.Fatalf("at build: keys = %v, want the span's key", keys)
	}
	r.AdvanceSpans(states, "test")
	if keys := r.NodeLeaseKeys(states); len(keys) != 1 {
		t.Fatalf("inside the span: keys = %v, want the span's key held", keys)
	}
	r.AdvanceSpans(states, "merge")
	if keys := r.NodeLeaseKeys(states); len(keys) != 0 {
		t.Fatalf("after test exits: keys = %v, want the span released", keys)
	}
}

func TestNodeLeaseRefusals(t *testing.T) {
	m, _ := spanRoute(t, nil, []string{"build->test", "test->merge"})
	options := Options{Agents: []string{"builder", "tester", "merger"}, SpecialAgent: "planner",
		Prompt: "go", Leases: map[string][]string{"builder": {"build:global"}}}
	cases := []struct {
		name  string
		span  NodeLease
		edges []string
		want  string
	}{
		{"unreachable end", NodeLease{FromNode: "test", ThroughNode: "build", Leases: []string{"build:global"}}, nil, "can never open"},
		{"undeclared anchor", NodeLease{FromNode: "build", ThroughNode: "nowhere", Leases: []string{"build:global"}}, nil, "does not declare"},
		{"no keys", NodeLease{AtNode: "merge"}, nil, "declares no leases"},
		{"not allowed", NodeLease{AtNode: "merge", Leases: []string{"stack:x/y/z"}}, nil, "may not require"},
		{"empty key", NodeLease{AtNode: "merge", Leases: []string{"  "}}, nil, "empty key"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			edges := c.edges
			if edges == nil {
				edges = []string{"build->test", "test->merge"}
			}
			_, r := spanRoute(t, []NodeLease{c.span}, edges)
			err := r.validate(m, options)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

// An agent's allow-list may use a prefix rule for keys that cannot be enumerated
// in a configuration: "stack:*" admits any stack key of any stack.
func TestAllowListPrefixAdmitsStackKeys(t *testing.T) {
	if !allowsKey([]string{"build:global", "stack:*"}, "stack:development/execution-configurator/blue") {
		t.Fatal("a stack key was refused by a stack:* entry")
	}
	if allowsKey([]string{"build:global"}, "stack:development/x/blue") {
		t.Fatal("a stack key was admitted with no stack entry")
	}
	if !allowsKey([]string{"merge:development"}, "merge:development") {
		t.Fatal("an exact entry was refused")
	}
}

// A configuration was supplied but declares no lease for any agent: every span
// requirement must be refused. This is distinct from a caller that supplied no
// configuration at all.
func TestEmptyAllowListRefusesAnyRequiredLease(t *testing.T) {
	m, r := spanRoute(t, []NodeLease{{AtNode: "merge", Leases: []string{"merge:development"}}},
		[]string{"build->test", "test->merge"})
	err := r.validate(m, Options{Agents: []string{"builder", "tester", "merger"}, SpecialAgent: "planner",
		Prompt: "go", Leases: map[string][]string{}})
	if err == nil || !strings.Contains(err.Error(), "may not require") {
		t.Fatalf("err = %v, want the undeclared requirement refused", err)
	}
	if !strings.Contains(err.Error(), "allowed: none") {
		t.Fatalf("err = %v, want the refusal to say no agent may require it", err)
	}
}

// A nil allow-list is a caller with no configuration at all; the check is
// skipped only for that case.
func TestNilAllowListSkipsTheAllowListCheck(t *testing.T) {
	m, r := spanRoute(t, []NodeLease{{AtNode: "merge", Leases: []string{"merge:development"}}},
		[]string{"build->test", "test->merge"})
	err := r.validate(m, Options{Agents: []string{"builder", "tester", "merger"}, SpecialAgent: "planner",
		Prompt: "go", Leases: nil})
	if err != nil {
		t.Fatalf("a caller with no configuration was refused: %v", err)
	}
}

// A span on a loop stays open across every pass. It closes only when the walk
// leaves the region, and a later entry to the start is a new epoch.
func TestSpanOnALoopStaysOpenUntilDefinitiveExit(t *testing.T) {
	r := &Route{
		Edges:      []string{"s0->s1", "s1->s0", "s1->done"},
		NodeLeases: []NodeLease{{FromNode: "s0", ThroughNode: "s1", Leases: []string{"build:global"}}},
	}
	states := []SpanState{SpanUnopened}
	steps := []struct {
		state string
		want  SpanState
	}{
		{"s0", SpanOpen},
		{"s1", SpanOpen},
		{"s0", SpanOpen},
		{"s1", SpanOpen},
		{"done", SpanClosed},
		{"s1", SpanClosed}, // an interior re-entry does not reopen
		{"s0", SpanOpen},   // a fresh start is a new epoch
	}
	for _, step := range steps {
		r.AdvanceSpans(states, step.state)
		if states[0] != step.want {
			t.Fatalf("after %s: state = %v, want %v", step.state, states[0], step.want)
		}
	}
}

// An atNode span on a loop is open for every visit and closes on the way out.
func TestAtNodeSpanOnALoopReopensOnTheNextVisit(t *testing.T) {
	r := &Route{
		Edges:      []string{"s0->s1", "s1->s1", "s1->done"},
		NodeLeases: []NodeLease{{AtNode: "s1", Leases: []string{"build:global"}}},
	}
	states := []SpanState{SpanUnopened}
	for _, state := range []string{"s0", "s1", "s1", "done"} {
		r.AdvanceSpans(states, state)
	}
	if states[0] != SpanClosed {
		t.Fatalf("after leaving the loop: state = %v, want closed", states[0])
	}
	r.AdvanceSpans(states, "s1")
	if states[0] != SpanOpen {
		t.Fatalf("a new visit did not open the span: %v", states[0])
	}
}

func TestPartitionColoursAreExclusiveInASpan(t *testing.T) {
	m, _ := spanRoute(t, nil, []string{"build->test", "test->merge"})
	options := Options{Agents: []string{"builder", "tester", "merger"}, SpecialAgent: "planner",
		Prompt: "go", Leases: map[string][]string{"builder": {"*"}}}
	conflict := NodeLease{AtNode: "build", Leases: []string{
		"ayode-institute/repo/partition:development/blue",
		"ayode-institute/repo/partition:development/green",
	}}
	_, r := spanRoute(t, []NodeLease{conflict}, []string{"build->test", "test->merge"})
	err := r.validate(m, options)
	if err == nil || !strings.Contains(err.Error(), "two colours") {
		t.Fatalf("both partition colours accepted: %v", err)
	}
	single := NodeLease{AtNode: "build", Leases: []string{"ayode-institute/repo/partition:development/blue"}}
	_, r = spanRoute(t, []NodeLease{single}, []string{"build->test", "test->merge"})
	if err := r.validate(m, options); err != nil {
		t.Fatalf("single partition colour refused: %v", err)
	}
	if err := ValidateLeaseKeys([]string{"prefix/partition:development/blue", "prefix/partition:development/green"}); err == nil {
		t.Fatal("ValidateLeaseKeys accepted both colours")
	}
	if err := ValidateLeaseKeys([]string{"prefix/partition:development/blue", "prefix/partition:production/blue"}); err != nil {
		t.Fatalf("distinct partitions refused: %v", err)
	}
}

func TestMergeLeaseRequiresASingleState(t *testing.T) {
	m, _ := spanRoute(t, nil, []string{"build->test", "test->merge"})
	options := Options{Agents: []string{"builder", "tester", "merger"}, SpecialAgent: "planner",
		Prompt: "go", Leases: map[string][]string{"builder": {"*"}}}
	wide := NodeLease{FromNode: "build", ThroughNode: "test", Leases: []string{"prefix/merge:development"}}
	_, r := spanRoute(t, []NodeLease{wide}, []string{"build->test", "test->merge"})
	err := r.validate(m, options)
	if err == nil || !strings.Contains(err.Error(), "single state") {
		t.Fatalf("multi-state merge span accepted: %v", err)
	}
	atNode := NodeLease{AtNode: "build", Leases: []string{"prefix/merge:development"}}
	_, r = spanRoute(t, []NodeLease{atNode}, []string{"build->test", "test->merge"})
	if err := r.validate(m, options); err != nil {
		t.Fatalf("single-state merge span refused: %v", err)
	}
}
