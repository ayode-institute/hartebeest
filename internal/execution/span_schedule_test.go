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

// The schedule is what a step's keys come from: a span opens at its fromNode and
// stays open across the states between, so an intervening state holds nothing of
// its own while the key stays live through it.
func TestSpanScheduleOpensAndClosesAcrossInterveningStates(t *testing.T) {
	r := &route.Route{NodeLeases: []route.NodeLease{
		{FromNode: "build", ThroughNode: "test", Leases: []string{"build:global"}},
		{AtNode: "merge", Leases: []string{"merge:development"}},
	}}
	s := newSpanSchedule(r)

	s.advance("build")
	if keys := r.NodeLeaseKeys(s.entered, s.exited); len(keys) != 1 || keys[0] != "build:global" {
		t.Fatalf("at build: %v, want the span's key", keys)
	}
	s.advance("review") // an intervening state that requires nothing
	if keys := r.NodeLeaseKeys(s.entered, s.exited); len(keys) != 1 || keys[0] != "build:global" {
		t.Fatalf("inside the span: %v, want the key still held", keys)
	}
	s.advance("test")
	if keys := r.NodeLeaseKeys(s.entered, s.exited); len(keys) != 1 || keys[0] != "build:global" {
		t.Fatalf("at the span's end: %v, want the key still held", keys)
	}
	s.advance("merge") // test has now exited: the build span closes, the merge span opens
	if keys := r.NodeLeaseKeys(s.entered, s.exited); len(keys) != 1 || keys[0] != "merge:development" {
		t.Fatalf("after the span closed: %v, want only the merge key", keys)
	}
	if stale := subtract(s.held, nil); len(stale) != 0 {
		t.Fatalf("an empty held set produced %v", stale)
	}
	if union := r.NodeLeaseUnion(); len(union) != 2 {
		t.Fatalf("union = %v, want both keys", union)
	}
}
