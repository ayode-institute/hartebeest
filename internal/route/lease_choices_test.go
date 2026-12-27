// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package route

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

const choiceMachine = `{
  "version": 2,
  "id": "choice-fixture",
  "start": "s0",
  "states": {
    "s0": {"agents": ["worker"], "next": ["s1"], "exit": ["e0"]},
    "s1": {"agents": ["worker"], "next": ["s2"], "exit": ["e1"]},
    "s2": {"agents": ["worker"], "next": ["s3"], "exit": ["e2"]},
    "s3": {"agents": ["worker"], "next": ["s4"], "exit": ["e3"]},
    "s4": {"agents": ["worker"], "next": ["s5"], "exit": ["e4"]},
    "s5": {"agents": ["worker"], "next": [], "exit": ["e5"]}
  },
  "terminalStates": ["s5"],
  "maxVisits": 3
}`

func choiceRoute(t *testing.T, sets []LeaseChoiceSet, spans []NodeLease) (*machine.Machine, *Route) {
	t.Helper()
	m, err := machine.Parse([]byte(choiceMachine))
	if err != nil {
		t.Fatalf("machine fixture: %v", err)
	}
	steps := map[string]Step{}
	edges := []string{}
	for i := 0; i < 6; i++ {
		steps[fmt.Sprintf("s%d", i)] = Step{Agent: "worker", Objective: "work"}
		if i < 5 {
			edges = append(edges, fmt.Sprintf("s%d->s%d", i, i+1))
		}
	}
	return m, &Route{
		Version: 2, Prompt: "go", Entry: "s0", Terminal: []string{"s5"},
		Steps: steps, Edges: edges, NodeLeases: spans, LeaseChoices: sets,
		Machine:   MachineRef{ID: m.ID, Version: m.Version, SHA256: m.Digest},
		Rationale: "fixture",
	}
}

func choiceSet(name string, options ...LeaseChoiceOption) LeaseChoiceSet {
	return LeaseChoiceSet{Name: name, Options: options}
}

func choiceOption(name string, keys ...string) LeaseChoiceOption {
	return LeaseChoiceOption{Name: name, Leases: keys}
}

func TestLeaseChoicesAcceptOneThroughFourOptions(t *testing.T) {
	names := []string{"alpha", "beta", "gamma", "delta"}
	for n := 1; n <= 4; n++ {
		t.Run(fmt.Sprintf("N=%d", n), func(t *testing.T) {
			var options []LeaseChoiceOption
			for i := 0; i < n; i++ {
				options = append(options, choiceOption(names[i], fmt.Sprintf("resource-%d", i)))
			}
			m, r := choiceRoute(t, []LeaseChoiceSet{choiceSet("zone", options...)},
				[]NodeLease{{AtNode: "s0", Choice: "zone"}})
			if err := r.validate(m, Options{Agents: []string{"worker"}, Prompt: "go", Leases: map[string][]string{"worker": {"resource-*"}}}); err != nil {
				t.Fatalf("N=%d choice set was refused: %v", n, err)
			}
		})
	}
}

// With N=3, three distinct-consuming spans are accepted; a fourth is refused.
func TestLeaseChoiceDistinctConsumerBudget(t *testing.T) {
	set := choiceSet("zone",
		choiceOption("alpha", "resource-a"),
		choiceOption("beta", "resource-b"),
		choiceOption("gamma", "resource-c"))
	spans := []NodeLease{
		{AtNode: "s0", Choice: "zone"},
		{AtNode: "s1", Choice: "zone"},
		{AtNode: "s2", Choice: "zone"},
	}
	m, r := choiceRoute(t, []LeaseChoiceSet{set}, spans)
	options := Options{Agents: []string{"worker"}, Prompt: "go", Leases: map[string][]string{"worker": {"resource-*"}}}
	if err := r.validate(m, options); err != nil {
		t.Fatalf("N=3 with three distinct spans was refused: %v", err)
	}
	spans = append(spans, NodeLease{AtNode: "s3", Choice: "zone"})
	m, r = choiceRoute(t, []LeaseChoiceSet{set}, spans)
	if err := r.validate(m, options); err == nil || !strings.Contains(err.Error(), "distinct-consuming") {
		t.Fatalf("N=3 with four distinct spans = %v, want distinct-consuming refusal", err)
	}
}

func TestLeaseChoiceRefusals(t *testing.T) {
	baseSet := choiceSet("zone",
		choiceOption("alpha", "resource-a"),
		choiceOption("beta", "resource-b"))
	allow := Options{Agents: []string{"worker"}, Prompt: "go", Leases: map[string][]string{"worker": {"resource-*"}}}

	cases := []struct {
		name  string
		sets  []LeaseChoiceSet
		spans []NodeLease
		allow map[string][]string
		want  string
	}{
		{
			name: "unallowed key in any option",
			sets: []LeaseChoiceSet{choiceSet("zone",
				choiceOption("alpha", "resource-a"),
				choiceOption("beta", "resource-b"))},
			spans: []NodeLease{{AtNode: "s0", Choice: "zone"}},
			allow: map[string][]string{"worker": {"resource-a"}},
			want:  "may not require",
		},
		{
			name:  "unknown option",
			sets:  []LeaseChoiceSet{baseSet},
			spans: []NodeLease{{AtNode: "s0", Choice: "zone", Option: "delta"}},
			want:  "does not declare",
		},
		{
			name: "duplicate option name",
			sets: []LeaseChoiceSet{choiceSet("zone",
				choiceOption("alpha", "resource-a"),
				choiceOption("alpha", "resource-b"))},
			spans: []NodeLease{{AtNode: "s0", Choice: "zone"}},
			want:  "declares option",
		},
		{
			name:  "empty option keys",
			sets:  []LeaseChoiceSet{choiceSet("zone", LeaseChoiceOption{Name: "alpha"})},
			spans: []NodeLease{{AtNode: "s0", Choice: "zone"}},
			want:  "declares no leases",
		},
		{
			name: "empty option key",
			sets: []LeaseChoiceSet{choiceSet("zone",
				choiceOption("alpha", "  "))},
			spans: []NodeLease{{AtNode: "s0", Choice: "zone"}},
			want:  "empty key",
		},
		{
			name:  "duplicate choice set",
			sets:  []LeaseChoiceSet{baseSet, baseSet},
			spans: []NodeLease{{AtNode: "s0", Choice: "zone"}},
			want:  "twice",
		},
		{
			name:  "undeclared choice set",
			sets:  nil,
			spans: []NodeLease{{AtNode: "s0", Choice: "zone"}},
			want:  "undeclared choice",
		},
		{
			name:  "choice and fixed leases together",
			sets:  []LeaseChoiceSet{baseSet},
			spans: []NodeLease{{AtNode: "s0", Choice: "zone", Leases: []string{"resource-c"}}},
			want:  "both leases and choice",
		},
		{
			name:  "option and reuse together",
			sets:  []LeaseChoiceSet{baseSet},
			spans: []NodeLease{{AtNode: "s0", Choice: "zone", Option: "alpha"}, {AtNode: "s1", Choice: "zone", Reuse: "0", Option: "beta"}},
			want:  "both option and reuse",
		},
		{
			name:  "reuse unknown span",
			sets:  []LeaseChoiceSet{baseSet},
			spans: []NodeLease{{AtNode: "s0", Choice: "zone"}, {AtNode: "s1", Choice: "zone", Reuse: "missing"}},
			want:  "does not name a prior span",
		},
		{
			name:  "reuse across choices",
			sets:  []LeaseChoiceSet{baseSet, choiceSet("other", choiceOption("alpha", "resource-x"), choiceOption("beta", "resource-y"))},
			spans: []NodeLease{{AtNode: "s0", Choice: "zone", ID: "first"}, {AtNode: "s1", Choice: "other", Reuse: "first"}},
			want:  "not",
		},
		{
			name:  "duplicate explicit option on two distinct spans",
			sets:  []LeaseChoiceSet{baseSet},
			spans: []NodeLease{{AtNode: "s0", Choice: "zone", Option: "alpha"}, {AtNode: "s1", Choice: "zone", Option: "alpha"}},
			want:  "selected by spans",
		},
		{
			name:  "duplicate span id",
			sets:  []LeaseChoiceSet{baseSet},
			spans: []NodeLease{{AtNode: "s0", Choice: "zone", ID: "same"}, {AtNode: "s1", Choice: "zone", ID: "same"}},
			want:  "reuses span id",
		},
		{
			name: "overlapping spans share a key under allowed bindings",
			sets: []LeaseChoiceSet{choiceSet("zone",
				choiceOption("alpha", "shared", "resource-a"),
				choiceOption("beta", "shared", "resource-b"))},
			spans: []NodeLease{
				{FromNode: "s0", ThroughNode: "s2", Choice: "zone"},
				{FromNode: "s0", ThroughNode: "s3", Choice: "zone"},
			},
			allow: map[string][]string{"worker": {"shared", "resource-*"}},
			want:  "overlapping spans",
		},
		{
			name: "fixed and choice span share a key",
			sets: []LeaseChoiceSet{choiceSet("zone",
				choiceOption("alpha", "shared", "resource-a"),
				choiceOption("beta", "resource-b"))},
			spans: []NodeLease{
				{FromNode: "s0", ThroughNode: "s2", Leases: []string{"shared"}},
				{FromNode: "s0", ThroughNode: "s3", Choice: "zone"},
			},
			allow: map[string][]string{"worker": {"shared", "resource-*"}},
			want:  "overlapping spans",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, r := choiceRoute(t, c.sets, c.spans)
			options := allow
			if c.allow != nil {
				options.Leases = c.allow
			}
			err := r.validate(m, options)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

func TestChoiceReuseSharesTargetBinding(t *testing.T) {
	set := choiceSet("zone",
		choiceOption("alpha", "resource-a"),
		choiceOption("beta", "resource-b"))
	m, r := choiceRoute(t, []LeaseChoiceSet{set}, []NodeLease{
		{AtNode: "s0", Choice: "zone", ID: "holder"},
		{AtNode: "s1", Choice: "zone", Reuse: "holder"},
	})
	if err := r.validate(m, Options{Agents: []string{"worker"}, Prompt: "go", Leases: map[string][]string{"worker": {"resource-*"}}}); err != nil {
		t.Fatalf("reuse span was refused: %v", err)
	}
	if got := r.ReuseTargetIndex(1); got != 0 {
		t.Fatalf("reuse target = %d, want 0", got)
	}
	if got := r.SpanChoiceRoot(1); got != 0 {
		t.Fatalf("reuse root = %d, want 0", got)
	}
	if keys := r.SpanLeaseKeys(1, "beta"); len(keys) != 1 || keys[0] != "resource-b" {
		t.Fatalf("reuse option keys = %v", keys)
	}
}

// Fixed-lease routes remain decodable and validated with the exact legacy shape.
func TestFixedLeaseRouteRemainsCompatible(t *testing.T) {
	m, err := machine.Parse([]byte(choiceMachine))
	if err != nil {
		t.Fatal(err)
	}
	document := `{
  "version": 2, "prompt": "go",
  "machine": {"id": "` + m.ID + `", "version": ` + fmt.Sprint(m.Version) + `, "sha256": "` + m.Digest + `"},
  "entry": "s0",
  "steps": {
    "s0": {"agent": "worker", "objective": "work"}, "s1": {"agent": "worker", "objective": "work"},
    "s2": {"agent": "worker", "objective": "work"}, "s3": {"agent": "worker", "objective": "work"},
    "s4": {"agent": "worker", "objective": "work"}, "s5": {"agent": "worker", "objective": "work"}
  },
  "edges": ["s0->s1", "s1->s2", "s2->s3", "s3->s4", "s4->s5"],
  "terminal": ["s5"],
  "nodeLeases": [{"atNode": "s0", "leases": ["resource-a"]}],
  "rationale": "fixed"
}`
	r, err := Parse([]byte(document), m, Options{Agents: []string{"worker"}, Prompt: "go", Leases: map[string][]string{"worker": {"resource-a"}}})
	if err != nil {
		t.Fatalf("fixed route refused: %v", err)
	}
	if len(r.LeaseChoices) != 0 || len(r.NodeLeases) != 1 || r.NodeLeases[0].Choice != "" {
		t.Fatalf("fixed route decoded with unexpected choice state: %+v", r)
	}
}
