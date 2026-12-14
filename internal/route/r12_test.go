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

const mergeMachineDocument = `{
  "version": 1,
  "id": "merge-fixture",
  "start": "build",
  "states": {
    "build": {"agents": ["builder"], "next": ["merged"], "exit": ["change.checkpointed"]},
    "merged": {"agents": ["agent-merge"], "next": [], "exit": ["development.merged"]}
  },
  "terminal": ["merged"],
  "maxVisits": 3
}`

// A walk with a merged state cannot reach that state unless the segment's one
// lease already covers the merge key: the holder refuses a later step that
// widens it (#8123's fifth cut delivered its PR and then stopped here).
func TestMergeStateRequiresTheMergeKeyOnTheFirstLockedStep(t *testing.T) {
	m, err := machine.Parse([]byte(mergeMachineDocument))
	if err != nil {
		t.Fatalf("machine fixture: %v", err)
	}
	options := Options{Agents: []string{"builder", "agent-merge"}, SpecialAgent: "planner", Prompt: "merge it"}
	cases := []struct {
		name    string
		locks   []string
		wantErr string
	}{
		{"absent", []string{"build:global"}, "does not declare merge:development"},
		{"present", []string{"build:global", "merge:development"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := &Route{Version: 2, Entry: "build", Terminal: []string{"merged"},
				Steps: map[string]Step{
					"build":  {Agent: "builder", Objective: "build", Locks: c.locks},
					"merged": {Agent: "agent-merge", Objective: "merge", Locks: []string{"merge:development"}},
				},
				Edges:   []string{"build->merged"},
				Machine: MachineRef{ID: m.ID, Version: m.Version, SHA256: m.Digest}}
			err := r.validate(m, options)
			if c.wantErr == "" {
				if err != nil && strings.Contains(err.Error(), "R12") {
					t.Fatalf("a declared merge key was refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("err = %v, want %q", err, c.wantErr)
			}
		})
	}
}
