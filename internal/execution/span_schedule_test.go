// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"testing"

	"github.com/ayode-institute/hartebeest/internal/route"
)

// A fork with a span down each arm, and a merge span at the join.
func forkFixture() *route.Route {
	return &route.Route{
		Edges: []string{"triaged->build", "build->left", "build->right", "left->merge", "right->merge"},
		NodeLeases: []route.NodeLease{
			{FromNode: "build", ThroughNode: "build", Leases: []string{"build:global"}},
			{AtNode: "left", Leases: []string{"stack:sil/x/blue"}},
			{AtNode: "right", Leases: []string{"stack:sil/y/green"}},
			{AtNode: "merge", Leases: []string{"merge:development"}},
		},
	}
}

// The keys a step sees are the spans open at that point: a span is open from its
// start's entry until the walk can no longer reach its end, and the states
// between require nothing.
func TestSpanScheduleKeysFollowTheOpenSpans(t *testing.T) {
	r := forkFixture()
	s := newSpanSchedule(r)

	s.advance("triaged")
	if keys := r.NodeLeaseKeys(s.states); len(keys) != 0 {
		t.Fatalf("at triaged: %v, want no lease", keys)
	}
	s.advance("build")
	if keys := r.NodeLeaseKeys(s.states); len(keys) != 1 || keys[0] != "build:global" {
		t.Fatalf("at build: %v, want the build span's key", keys)
	}
	s.advance("left")
	if keys := r.NodeLeaseKeys(s.states); len(keys) != 1 || keys[0] != "stack:sil/x/blue" {
		t.Fatalf("at left: %v, want only the left arm's key", keys)
	}
	s.advance("merge")
	if keys := r.NodeLeaseKeys(s.states); len(keys) != 1 || keys[0] != "merge:development" {
		t.Fatalf("at merge: %v, want only the merge key", keys)
	}
}

// Nothing is taken before the first span opens. A lease minted at triage would
// hold the merge key through the whole build, and a sibling route merging a
// different change would be blocked by a run nowhere near the trunk.
func TestSpanScheduleAcquiresNothingBeforeTheFirstSpan(t *testing.T) {
	r := forkFixture()
	s := newSpanSchedule(r)

	s.advance("triaged")
	if keys := s.acquisition(r, "triaged", r.NodeLeaseKeys(s.states)); len(keys) != 0 {
		t.Fatalf("at triaged: acquisition = %v, want nothing", keys)
	}
	s.advance("build")
	taken := s.acquisition(r, "build", r.NodeLeaseKeys(s.states))
	if len(taken) != 4 {
		t.Fatalf("at build: acquisition = %v, want every span the walk can still open", taken)
	}
}

// Once the walk commits to the left arm, the right arm's key and the closed build
// span are handed back: a lease that can be expanded can still be shrunk, and
// holding a key the walk cannot use blocks whoever else needs it.
func TestSpanScheduleHandsBackSpansTheWalkLeftBehind(t *testing.T) {
	r := forkFixture()
	s := newSpanSchedule(r)

	s.advance("build")
	s.held = s.acquisition(r, "build", r.NodeLeaseKeys(s.states))
	if len(s.held) != 4 {
		t.Fatalf("held at build = %v, want four keys", s.held)
	}
	s.advance("left")
	keep := s.acquisition(r, "left", r.NodeLeaseKeys(s.states))
	if len(keep) != 2 || keep[0] != "stack:sil/x/blue" || keep[1] != "merge:development" {
		t.Fatalf("keep at left = %v, want the left arm and the merge", keep)
	}
	stale := subtract(s.held, keep)
	if len(stale) != 2 || stale[0] != "build:global" || stale[1] != "stack:sil/y/green" {
		t.Fatalf("stale at left = %v, want the closed build span and the untaken right arm", stale)
	}
}

// A span on a loop stays open for every pass; a definitive exit removes it from
// both the open and the openable set, and a fresh start reopens it for a new
// acquisition.
func TestSpanScheduleReopensOnlyOnAFreshStart(t *testing.T) {
	r := &route.Route{
		Edges:      []string{"s0->s1", "s1->s0", "s1->done"},
		NodeLeases: []route.NodeLease{{FromNode: "s0", ThroughNode: "s1", Leases: []string{"build:global"}}},
	}
	s := newSpanSchedule(r)
	for _, state := range []string{"s0", "s1", "s0", "s1"} {
		s.advance(state)
		if keys := r.NodeLeaseKeys(s.states); len(keys) != 1 {
			t.Fatalf("inside the loop at %s: keys = %v, want the span held", state, keys)
		}
	}
	s.advance("done")
	if keys := r.NodeLeaseKeys(s.states); len(keys) != 0 {
		t.Fatalf("after the definitive exit: keys = %v, want none", keys)
	}
	if keys := r.OpenableLeaseKeys(s.states, "done"); len(keys) != 0 {
		t.Fatalf("a closed span was still openable: %v", keys)
	}
	s.advance("s1")
	if keys := r.NodeLeaseKeys(s.states); len(keys) != 0 {
		t.Fatalf("an interior re-entry reopened the span: %v", keys)
	}
	s.advance("s0")
	if keys := r.NodeLeaseKeys(s.states); len(keys) != 1 {
		t.Fatalf("a fresh start did not reopen the span: %v", keys)
	}
}

// A resumed schedule is reconstructed from the states the journal replayed, not
// from a single current state.
func TestSpanScheduleCanBeSeededFromAReplay(t *testing.T) {
	r := forkFixture()
	s := newSpanSchedule(r)
	for _, state := range []string{"triaged", "build", "left"} {
		s.advance(state)
	}
	if keys := r.NodeLeaseKeys(s.states); len(keys) != 1 || keys[0] != "stack:sil/x/blue" {
		t.Fatalf("replayed schedule keys = %v, want the left arm", keys)
	}
}
