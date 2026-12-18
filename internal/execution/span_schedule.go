// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import "github.com/ayode-institute/hartebeest/internal/route"

// spanSchedule tracks the state of every lease span at the walk's current state.
// A span opens on its start, stays open while the walk can still reach its end,
// and closes when the walk leaves it for good. A later entry to the start opens a
// new epoch, which the holder satisfies by expanding the current lease or, when
// the run holds none, by acquiring a new one.
type spanSchedule struct {
	route  *route.Route
	states []route.SpanState
	last   string
	held   []string
}

func newSpanSchedule(r *route.Route) *spanSchedule {
	return &spanSchedule{
		route:  r,
		states: make([]route.SpanState, len(r.NodeLeases)),
	}
}

// advance records that the walk has entered state. Consecutive calls for the
// same state are a no-op, so a replayed schedule and the live loop can both
// advance the current state without closing a span that the state itself keeps
// open.
func (s *spanSchedule) advance(state string) {
	if s.route == nil || s.last == state {
		return
	}
	s.route.AdvanceSpans(s.states, state)
	s.last = state
}

// acquisition is the key set to take when the walk is at state now and the open
// spans require open. A state before the first span opens takes nothing: a lease
// minted there would hold a later span's key through steps that do not need it.
// Once a span is open the run takes every span this walk can still open, because
// a later new epoch expands the same lease rather than racing a release-and-
// re-acquire.
// subtract returns the keys in held that are absent from keep.
func subtract(held, keep []string) []string {
	keepSet := make(map[string]bool, len(keep))
	for _, key := range keep {
		keepSet[key] = true
	}
	var out []string
	for _, key := range held {
		if !keepSet[key] {
			out = append(out, key)
		}
	}
	return out
}

func (s *spanSchedule) acquisition(r *route.Route, now string, open []string) []string {
	if len(open) == 0 {
		return nil
	}
	return r.OpenableLeaseKeys(s.states, now)
}
