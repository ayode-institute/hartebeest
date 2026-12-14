// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import "github.com/ayode-institute/hartebeest/internal/route"

// spanSchedule tracks the states the executed walk has entered and exited, so a
// step's lease keys are the spans open at that point in THIS run. A key required
// by an earlier step and a later one stays held across the states between them,
// which is exactly what a span declares.
type spanSchedule struct {
	entered map[string]bool
	exited  map[string]bool
	last    string
	held    []string
}

func newSpanSchedule(r *route.Route) *spanSchedule {
	return &spanSchedule{
		entered: map[string]bool{},
		exited:  map[string]bool{},
	}
}

// advance records that the walk has left the previous state and entered this one.
func (s *spanSchedule) advance(state string) {
	if s.last != "" {
		s.exited[s.last] = true
	}
	s.entered[state] = true
	s.last = state
}

// acquisition is the key set to take when the walk is at state now and the open
// spans require open. A state before the first span opens takes nothing: a lease
// minted there would hold a later span's key through steps that do not need it.
// Once a span is open the run takes every span this walk can still open, because
// a lease cannot be widened afterwards and a key a later span needs cannot be
// handed back and re-taken.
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
	return r.OpenableLeaseKeys(s.entered, s.exited, now)
}
