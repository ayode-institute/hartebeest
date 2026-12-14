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

// A route is planned for ONE class of change, so it carries that class's tail and
// names the tails it does not carry. Omitting by name keeps every disclaimed
// outcome visible; silence is what the old whole-graph rule refused.
func TestRouteMayOmitATailItNames(t *testing.T) {
	m, err := machine.Parse([]byte(mergeMachineDocument))
	if err != nil {
		t.Fatalf("machine fixture: %v", err)
	}
	options := Options{Agents: []string{"builder", "agent-merge"}, SpecialAgent: "planner", Prompt: "merge it"}
	base := func() *Route {
		return &Route{Version: 2, Prompt: "merge it", Entry: "build", Terminal: []string{"merged"},
			Steps: map[string]Step{
				"build":  {Agent: "builder", Objective: "build", Locks: []string{"build:global", "merge:development"}},
				"merged": {Agent: "agent-merge", Objective: "merge", Locks: []string{"merge:development"}},
			},
			Machine: MachineRef{ID: m.ID, Version: m.Version, SHA256: m.Digest}, Rationale: "one class of change, one tail"}
	}

	// Both states declared: the edge between them must be acknowledged.
	r := base()
	r.Edges = []string{"build->merged"}
	if err := r.validate(m, options); err != nil {
		t.Fatalf("the acknowledged route was refused: %v", err)
	}

	// A route that disclaims another tail by name is admitted.
	r = base()
	r.Edges = []string{"build->merged"}
	r.Omits = []Omit{{Edge: "build->merged", Because: "not this class"}}
	if err := r.validate(m, options); err == nil || !strings.Contains(err.Error(), "both of its states are declared") {
		t.Fatalf("omitting an edge between two declared states was accepted: %v", err)
	}

	// An omission with no reason is refused.
	r = base()
	r.Edges = []string{"build->merged"}
	r.Omits = []Omit{{Edge: "merged->nowhere", Because: ""}}
	if err := r.validate(m, options); err == nil || !strings.Contains(err.Error(), "not a machine edge") && !strings.Contains(err.Error(), "carries no reason") {
		t.Fatalf("an unreasoned omission was accepted: %v", err)
	}
}
