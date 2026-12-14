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
// start's entry until its end's exit, and the states between require nothing.
func TestSpanScheduleKeysFollowTheOpenSpans(t *testing.T) {
	r := forkFixture()
	s := newSpanSchedule(r)

	s.advance("triaged")
	if keys := r.NodeLeaseKeys(s.entered, s.exited, "triaged"); len(keys) != 0 {
		t.Fatalf("at triaged: %v, want no lease", keys)
	}
	s.advance("build")
	if keys := r.NodeLeaseKeys(s.entered, s.exited, "build"); len(keys) != 1 || keys[0] != "build:global" {
		t.Fatalf("at build: %v, want the build span's key", keys)
	}
	s.advance("left")
	if keys := r.NodeLeaseKeys(s.entered, s.exited, "left"); len(keys) != 1 || keys[0] != "stack:sil/x/blue" {
		t.Fatalf("at left: %v, want only the left arm's key", keys)
	}
	s.advance("merge")
	if keys := r.NodeLeaseKeys(s.entered, s.exited, "merge"); len(keys) != 1 || keys[0] != "merge:development" {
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
	if keys := s.acquisition(r, "triaged", r.NodeLeaseKeys(s.entered, s.exited, "triaged")); len(keys) != 0 {
		t.Fatalf("at triaged: acquisition = %v, want nothing", keys)
	}
	s.advance("build")
	taken := s.acquisition(r, "build", r.NodeLeaseKeys(s.entered, s.exited, "build"))
	if len(taken) != 4 {
		t.Fatalf("at build: acquisition = %v, want every span the walk can still open", taken)
	}
}

// Once the walk commits to the left arm, the right arm's key and the closed build
// span are handed back: a lease that cannot be widened can still be shrunk, and
// holding a key the walk cannot use blocks whoever else needs it.
func TestSpanScheduleHandsBackSpansTheWalkLeftBehind(t *testing.T) {
	r := forkFixture()
	s := newSpanSchedule(r)

	s.advance("build")
	s.held = s.acquisition(r, "build", r.NodeLeaseKeys(s.entered, s.exited, "build"))
	if len(s.held) != 4 {
		t.Fatalf("held at build = %v, want four keys", s.held)
	}
	s.advance("left")
	keep := s.acquisition(r, "left", r.NodeLeaseKeys(s.entered, s.exited, "left"))
	if len(keep) != 2 || keep[0] != "stack:sil/x/blue" || keep[1] != "merge:development" {
		t.Fatalf("keep at left = %v, want the left arm and the merge", keep)
	}
	stale := subtract(s.held, keep)
	if len(stale) != 2 || stale[0] != "build:global" || stale[1] != "stack:sil/y/green" {
		t.Fatalf("stale at left = %v, want the closed build span and the untaken right arm", stale)
	}
}
