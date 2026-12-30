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
			{AtNode: "left", Leases: []string{"resource:x/alpha"}},
			{AtNode: "right", Leases: []string{"resource:y/beta"}},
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
	if keys := r.NodeLeaseKeys(s.states); len(keys) != 1 || keys[0] != "resource:x/alpha" {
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
	if keys := s.acquisition(r.NodeLeaseKeys(s.states)); len(keys) != 0 {
		t.Fatalf("at triaged: acquisition = %v, want nothing", keys)
	}
	s.advance("build")
	taken := s.acquisition(r.NodeLeaseKeys(s.states))
	if len(taken) != 1 || taken[0] != "build:global" {
		t.Fatalf("at build: acquisition = %v, want only the open span", taken)
	}
}

// Once the walk commits to the left arm, the right arm's key and the closed build
// span are handed back: a lease that can be expanded can still be shrunk, and
// holding a key the walk cannot use blocks whoever else needs it.
func TestSpanScheduleHandsBackSpansTheWalkLeftBehind(t *testing.T) {
	r := forkFixture()
	s := newSpanSchedule(r)

	s.advance("build")
	s.held = s.acquisition(r.NodeLeaseKeys(s.states))
	if len(s.held) != 1 || s.held[0] != "build:global" {
		t.Fatalf("held at build = %v, want only the open build span", s.held)
	}
	s.advance("left")
	keep := s.acquisition(r.NodeLeaseKeys(s.states))
	if len(keep) != 1 || keep[0] != "resource:x/alpha" {
		t.Fatalf("keep at left = %v, want the left arm", keep)
	}
	stale := subtract(s.held, keep)
	if len(stale) != 1 || stale[0] != "build:global" {
		t.Fatalf("stale at left = %v, want the closed build span", stale)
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

	s.advance("s1")
	if keys := r.NodeLeaseKeys(s.states); len(keys) != 0 {
		t.Fatalf("an interior re-entry reopened the span: %v", keys)
	}
	s.advance("s0")
	if keys := r.NodeLeaseKeys(s.states); len(keys) != 1 {
		t.Fatalf("a fresh start did not reopen the span: %v", keys)
	}
}

// exitWhen outsideStates closes a choice span on a rework state and hands its
// key back before a later step, even though throughNode remains reachable.
func TestSpanScheduleOutsideStatesClosesChoiceSpanOnRework(t *testing.T) {
	set := route.LeaseChoiceSet{Name: "zone", Options: []route.LeaseChoiceOption{
		{Name: "alpha", Leases: []string{"resource-a"}},
	}}
	r := &route.Route{
		Edges: []string{
			"target-build->target-deploy", "target-deploy->target-validate",
			"target-validate->rework", "rework->target-deploy",
			"rework->done",
		},
		NodeLeases: []route.NodeLease{{
			FromNode: "target-build", ThroughNode: "target-validate", Choice: "zone",
			ExitWhen: &route.NodeLeaseExitWhen{OutsideStates: []string{"target-build", "target-deploy", "target-validate"}},
		}},
		LeaseChoices: []route.LeaseChoiceSet{set},
	}
	s := newSpanSchedule(r)
	s.advance("target-build")
	if got := s.candidateLeases(r); len(got) != 1 || len(got[0].keys) != 1 || got[0].keys[0] != "resource-a" {
		t.Fatalf("at target-build: candidates = %v, want resource-a", got)
	}
	s.advance("target-deploy")
	if got := s.candidateLeases(r); len(got) != 1 || len(got[0].keys) != 1 || got[0].keys[0] != "resource-a" {
		t.Fatalf("at target-deploy: candidates = %v, want resource-a", got)
	}
	s.advance("rework")
	if got := s.candidateLeases(r); len(got) != 0 {
		t.Fatalf("at rework: candidates = %v, want none (span closed by outsideStates)", got)
	}
	if got := s.acquisition(r.NodeLeaseKeys(s.states)); len(got) != 0 {
		t.Fatalf("at rework: keys = %v, want none", got)
	}
	s.advance("target-deploy") // interior re-entry does not reopen
	if got := s.candidateLeases(r); len(got) != 0 {
		t.Fatalf("at re-entered target-deploy: candidates = %v, want none", got)
	}
	s.advance("target-build")
	if got := s.candidateLeases(r); len(got) != 1 || len(got[0].keys) != 1 || got[0].keys[0] != "resource-a" {
		t.Fatalf("fresh target-build: candidates = %v, want resource-a reopened", got)
	}
}

// A resumed schedule is reconstructed from the states the journal replayed, not
// A resumed schedule is reconstructed from the states the journal replayed, not
// from a single current state.
func TestSpanScheduleCanBeSeededFromAReplay(t *testing.T) {
	r := forkFixture()
	s := newSpanSchedule(r)
	for _, state := range []string{"triaged", "build", "left"} {
		s.advance(state)
	}
	if keys := r.NodeLeaseKeys(s.states); len(keys) != 1 || keys[0] != "resource:x/alpha" {
		t.Fatalf("replayed schedule keys = %v, want the left arm", keys)
	}
}

// An atNode span is active only while the walk is at that exact state. A loop
// that makes the node reachable again does not keep the lease through the
// planning/disposition states in between.
func TestAtNodeSpanClosesWhenTheWalkLeavesTheNode(t *testing.T) {
	r := &route.Route{
		Edges:      []string{"build->review", "review->planning", "planning->build", "review->done"},
		NodeLeases: []route.NodeLease{{AtNode: "build", Leases: []string{"build:global"}}},
	}
	s := newSpanSchedule(r)
	for _, step := range []struct {
		state string
		keys  int
	}{
		{"build", 1},
		{"review", 0},
		{"planning", 0},
		{"build", 1},
	} {
		s.advance(step.state)
		open := r.NodeLeaseKeys(s.states)
		if got := s.acquisition(open); len(got) != step.keys {
			t.Fatalf("at %s: acquisition = %v, want %d key(s)", step.state, got, step.keys)
		}
	}
}

// Entering a later atNode state takes that state's key and does not carry the
// earlier node's key forward.
func TestAtNodeDoesNotHoldALaterNode(t *testing.T) {
	r := &route.Route{
		Edges: []string{"implemented->review", "review->merged", "merged->deployed"},
		NodeLeases: []route.NodeLease{
			{AtNode: "implemented", Leases: []string{"build:global"}},
			{AtNode: "merged", Leases: []string{"merge:development"}},
		},
	}
	s := newSpanSchedule(r)
	for _, step := range []struct {
		state string
		key   string
	}{
		{"implemented", "build:global"},
		{"review", ""},
		{"merged", "merge:development"},
	} {
		s.advance(step.state)
		got := s.acquisition(r.NodeLeaseKeys(s.states))
		if step.key == "" {
			if len(got) != 0 {
				t.Fatalf("at %s: acquisition = %v, want nothing", step.state, got)
			}
			continue
		}
		if len(got) != 1 || got[0] != step.key {
			t.Fatalf("at %s: acquisition = %v, want %s", step.state, got, step.key)
		}
	}
}

// The 8606 route shape: an atNode build lease and a later atNode merge lease.
// After the build step, a review that loops back to planning/disposition must
// not keep build:global, and the merge key is not taken before the merge state.
func TestBuildLeaseIsReleasedWhenTheRouteLoopsBackToPlanning(t *testing.T) {
	r := &route.Route{
		Edges: []string{
			"triaged->planned", "planned->plan-reviewed", "plan-reviewed->implemented",
			"plan-reviewed->disposition", "disposition->planned", "disposition->implemented",
			"implemented->feature-reviewed", "feature-reviewed->disposition",
			"feature-reviewed->api-checked", "api-checked->check-alpha",
			"check-alpha->check-beta", "check-beta->pull-request",
			"pull-request->pull-request-reviewed", "pull-request-reviewed->merged",
			"merged->deployed", "deployed->archived",
		},
		NodeLeases: []route.NodeLease{
			{AtNode: "implemented", Leases: []string{"build:global", "resource:x/alpha"}},
			{AtNode: "merged", Leases: []string{"merge:development"}},
			{AtNode: "deployed", Leases: []string{"resource:x/alpha"}},
		},
	}
	s := newSpanSchedule(r)
	for _, state := range []string{"triaged", "planned", "plan-reviewed", "implemented"} {
		s.advance(state)
	}
	atBuild := s.acquisition(r.NodeLeaseKeys(s.states))
	if len(atBuild) != 2 || atBuild[0] != "build:global" || atBuild[1] != "resource:x/alpha" {
		t.Fatalf("at implemented = %v, want the build and stack keys only", atBuild)
	}
	for _, state := range []string{"feature-reviewed", "disposition", "planned", "plan-reviewed"} {
		s.advance(state)
		if keys := s.acquisition(r.NodeLeaseKeys(s.states)); len(keys) != 0 {
			t.Fatalf("at %s after the build visit = %v, want no lease", state, keys)
		}
	}
	s.advance("implemented")
	if keys := s.acquisition(r.NodeLeaseKeys(s.states)); len(keys) != 2 || keys[0] != "build:global" {
		t.Fatalf("re-entry to implemented = %v, want a fresh build lease", keys)
	}
	for _, state := range []string{"feature-reviewed", "api-checked", "check-alpha", "check-beta", "pull-request", "pull-request-reviewed", "merged"} {
		s.advance(state)
	}
	if keys := s.acquisition(r.NodeLeaseKeys(s.states)); len(keys) != 1 || keys[0] != "merge:development" {
		t.Fatalf("at merged = %v, want only the merge key", keys)
	}
}
