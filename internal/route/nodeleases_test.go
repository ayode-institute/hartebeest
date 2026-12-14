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
  "version": 1,
  "id": "span-fixture",
  "start": "build",
  "states": {
    "build": {"agents": ["builder"], "next": ["test"], "exit": ["change.checkpointed"]},
    "test":  {"agents": ["tester"],  "next": ["merge"], "exit": ["verified"]},
    "merge": {"agents": ["merger"],  "next": [], "exit": ["merged"]}
  },
  "terminal": ["merge"],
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

	if keys := r.NodeLeaseKeys(map[string]bool{"build": true}, map[string]bool{}); len(keys) != 1 {
		t.Fatalf("at build: keys = %v, want the span's key", keys)
	}
	if keys := r.NodeLeaseKeys(map[string]bool{"build": true, "test": false}, map[string]bool{}); len(keys) != 1 {
		t.Fatalf("inside the span: keys = %v, want the span's key held", keys)
	}
	if keys := r.NodeLeaseKeys(map[string]bool{"build": true, "test": true}, map[string]bool{"test": true}); len(keys) != 0 {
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
