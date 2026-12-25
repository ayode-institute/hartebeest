// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"testing"

	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/route"
)

// A run that stopped between a completed visit and the next step's launch left a
// stop under the completed step, because that was the step the harness held when
// the launch failed. The walk had already advanced, so the attempt is the next
// state's. Reading it as an attempt on the completed state parks the walk where
// the journal has left it, and every later resume refuses the record.
func TestReplayReadsAPostCompletionStopAsTheNextStatesAttempt(t *testing.T) {
	document := &machine.Machine{
		MaxVisits: 6,
		States: map[string]machine.State{
			"triaged": {Agents: []string{"dispatcher"}, Next: []machine.Edge{{To: "planned"}}},
			"planned": {Agents: []string{"planner"}, Next: []machine.Edge{{To: "triaged"}}},
		},
	}
	accepted := &route.Route{Entry: "triaged", Steps: map[string]route.Step{
		"triaged": {Agent: "dispatcher", Objective: "select"},
		"planned": {Agent: "planner", Objective: "plan"},
	}}
	entries := []Entry{
		{StepID: "triaged-1", State: "triaged", Outcome: "completed"},
		{StepID: "triaged-1", State: "triaged", Outcome: "stopped", Failure: "work", Reason: "registry address refused"},
	}
	position, current, _, err := replay(document, accepted, entries)
	if err != nil {
		t.Fatalf("a post-completion stop was refused: %v", err)
	}
	if current != "planned" {
		t.Fatalf("current = %q, want planned", current)
	}
	if position.attempts["planned"] != 1 {
		t.Fatalf("attempts[planned] = %d, want 1", position.attempts["planned"])
	}
	if used := position.retryBudgetUsed("planned"); used != 1 {
		t.Fatalf("budget used = %d, want 1", used)
	}
}

// A step that took a lease records it in the journal. That row belongs to the
// visit, not to the walk, so replay must read it and continue rather than refuse
// the whole journal: #8123 could not be resumed for any reason once its
// implemented step had taken a lease ("journal entry 62 has outcome \"lease\"").
func TestReplayReadsALeaseRowAndContinues(t *testing.T) {
	document := &machine.Machine{
		MaxVisits: 6,
		States: map[string]machine.State{
			"triaged": {Agents: []string{"dispatcher"}, Next: []machine.Edge{{To: "planned"}}},
			"planned": {Agents: []string{"planner"}, Next: []machine.Edge{{To: "triaged"}}},
		},
	}
	accepted := &route.Route{Entry: "triaged", Steps: map[string]route.Step{
		"triaged": {Agent: "dispatcher", Objective: "select"},
		"planned": {Agent: "planner", Objective: "plan"},
	}}
	entries := []Entry{
		{StepID: "triaged-1", State: "triaged", Outcome: "completed"},
		{StepID: "triaged-1", State: "triaged", Outcome: "routed", FromState: "triaged", ToState: "planned"},
		{StepID: "planned-1", State: "planned", Outcome: "lease", Reason: "lse_15_deadbeef"},
		{StepID: "planned-1", State: "planned", Outcome: "progress"},
	}
	position, current, _, err := replay(document, accepted, entries)
	if err != nil {
		t.Fatalf("a journal holding a lease row was refused: %v", err)
	}
	if current != "planned" {
		t.Fatalf("current = %q, want planned", current)
	}
	if position.attempts["planned"] != 0 {
		t.Fatalf("attempts[planned] = %d, want 0: a lease is not an attempt", position.attempts["planned"])
	}
}

// A stop that is not the record of a post-completion launch failure still has to
// name the state the walk is in; the tolerance above must not silently re-home an
// unrelated stop.
func TestReplayStillRefusesAStopThatDoesNotBelongToTheWalk(t *testing.T) {
	document := &machine.Machine{
		MaxVisits: 6,
		States: map[string]machine.State{
			"triaged": {Agents: []string{"dispatcher"}, Next: []machine.Edge{{To: "planned"}}},
			"planned": {Agents: []string{"planner"}, Next: []machine.Edge{{To: "triaged"}}},
		},
	}
	accepted := &route.Route{Entry: "triaged", Steps: map[string]route.Step{
		"triaged": {Agent: "dispatcher", Objective: "select"},
		"planned": {Agent: "planner", Objective: "plan"},
	}}
	entries := []Entry{
		{StepID: "triaged-1", State: "triaged", Outcome: "stopped", Failure: "work"},
		{StepID: "triaged-1", State: "triaged", Outcome: "completed"},
		{StepID: "triaged-2", State: "triaged", Outcome: "stopped", Failure: "work"},
	}
	if _, _, _, err := replay(document, accepted, entries); err == nil {
		t.Fatal("a stop under a state the walk had left was accepted")
	}
}

// Replay records the states the walk actually entered, in order, so a resumed
// run can reconstruct its lease-span schedule instead of starting empty.
func TestReplayRecordsSpanStatesInOrder(t *testing.T) {
	document := &machine.Machine{
		MaxVisits: 6,
		States: map[string]machine.State{
			"s0":   {Agents: []string{"builder"}, Next: []machine.Edge{{To: "s1"}}},
			"s1":   {Agents: []string{"tester"}, Next: []machine.Edge{{To: "done"}}},
			"done": {Agents: []string{"merger"}, Next: []machine.Edge{}},
		},
	}
	accepted := &route.Route{
		Entry: "s0",
		Steps: map[string]route.Step{
			"s0":   {Agent: "builder", Objective: "build"},
			"s1":   {Agent: "tester", Objective: "test"},
			"done": {Agent: "merger", Objective: "merge"},
		},
		Edges:      []string{"s0->s1", "s1->done"},
		NodeLeases: []route.NodeLease{{FromNode: "s0", ThroughNode: "s1", Leases: []string{"build:global"}}},
	}
	entries := []Entry{
		{StepID: "s0-1", State: "s0", Outcome: "completed"},
		{StepID: "s0-1", State: "s0", FromState: "s0", ToState: "s1", Outcome: "routed"},
	}
	position, current, _, err := replay(document, accepted, entries)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if current != "s1" {
		t.Fatalf("current = %q, want s1", current)
	}
	if len(position.visited) != 2 || position.visited[0] != "s0" || position.visited[1] != "s1" {
		t.Fatalf("visited = %v, want [s0 s1]", position.visited)
	}
	schedule := newSpanSchedule(accepted)
	for _, state := range position.visited {
		schedule.advance(state)
	}
	if keys := accepted.NodeLeaseKeys(schedule.states); len(keys) != 1 || keys[0] != "build:global" {
		t.Fatalf("resumed schedule keys = %v, want the span held at s1", keys)
	}
}

// The release row is the other half of the lease record. It is evidence about
// the hold, not a step, so a resume reads it and continues.
func TestReplayReadsALeaseReleaseRowAndContinues(t *testing.T) {
	document := &machine.Machine{
		MaxVisits: 6,
		States: map[string]machine.State{
			"triaged": {Agents: []string{"dispatcher"}, Next: []machine.Edge{{To: "planned"}}},
			"planned": {Agents: []string{"planner"}, Next: []machine.Edge{{To: "triaged"}}},
		},
	}
	accepted := &route.Route{Entry: "triaged", Steps: map[string]route.Step{
		"triaged": {Agent: "dispatcher", Objective: "select"},
		"planned": {Agent: "planner", Objective: "plan"},
	}}
	entries := []Entry{
		{StepID: "triaged-1", State: "triaged", Outcome: "completed"},
		{StepID: "triaged-1", State: "triaged", Outcome: "routed", FromState: "triaged", ToState: "planned"},
		{StepID: "planned-1", State: "planned", Outcome: "lease-release", Reason: "released lse_15 keys=build:global"},
	}
	position, current, _, err := replay(document, accepted, entries)
	if err != nil {
		t.Fatalf("a journal holding a lease-release row was refused: %v", err)
	}
	if current != "planned" {
		t.Fatalf("current = %q, want planned", current)
	}
	if position.attempts["planned"] != 0 {
		t.Fatalf("release row counted as an attempt: %+v", position.attempts)
	}
}

// A step whose output failed its contract records the correction inside the same
// visit. The row moves neither the walk nor the counters, so replay must read it
// and continue: #8666 could not be resumed for any reason once its plan step had
// corrected a schema ("journal entry 9 has outcome \"contract.correction\"").
func TestReplayReadsAContractCorrectionAndContinues(t *testing.T) {
	document := &machine.Machine{
		MaxVisits: 6,
		States: map[string]machine.State{
			"planned":       {Agents: []string{"planner"}, Next: []machine.Edge{{To: "plan-reviewed"}}},
			"plan-reviewed": {Agents: []string{"reviewer"}, Next: []machine.Edge{{To: "planned"}}},
		},
	}
	accepted := &route.Route{Entry: "planned", Steps: map[string]route.Step{
		"planned":       {Agent: "planner", Objective: "plan"},
		"plan-reviewed": {Agent: "reviewer", Objective: "review"},
	}}
	entries := []Entry{
		{StepID: "planned-1", State: "planned", Outcome: "contract.correction", Reason: "attempt 1: acceptance_criteria must be snake_case"},
		{StepID: "planned-1", State: "planned", Outcome: "completed"},
		{StepID: "planned-1", State: "planned", Outcome: "routed", FromState: "planned", ToState: "plan-reviewed"},
	}
	position, current, _, err := replay(document, accepted, entries)
	if err != nil {
		t.Fatalf("a journal holding a contract correction was refused: %v", err)
	}
	if current != "plan-reviewed" {
		t.Fatalf("current = %q, want plan-reviewed", current)
	}
	if position.attempts["planned"] != 1 {
		t.Fatalf("attempts[planned] = %d, want 1: a correction is not a visit", position.attempts["planned"])
	}
}

// A convergence record lives on the routed row, so a resumed run must restore it
// for the state the convergence entered. A following routed row without a record
// clears it: the notice belongs only to the visit created by convergence.
func TestReplayRestoresAndClearsTheConvergenceRecord(t *testing.T) {
	document := &machine.Machine{
		MaxVisits: 6,
		States: map[string]machine.State{
			"reviewed":    {Agents: []string{"reviewer"}, Next: []machine.Edge{{To: "disposition"}}},
			"disposition": {Agents: []string{"planner"}, Next: []machine.Edge{{To: "reviewed"}}},
		},
	}
	accepted := &route.Route{Entry: "reviewed", Steps: map[string]route.Step{
		"reviewed":    {Agent: "reviewer", Objective: "review"},
		"disposition": {Agent: "planner", Objective: "dispose"},
	}}
	record := &ConvergenceRecord{Evidence: "review.verdict", Findings: []string{"F2"}, After: 2, Route: "disposition"}
	entries := []Entry{
		{StepID: "reviewed-1", State: "reviewed", Outcome: "completed"},
		{StepID: "reviewed-1", State: "reviewed", FromState: "reviewed", ToState: "disposition", Outcome: "routed", Convergence: record},
	}
	position, current, _, err := replay(document, accepted, entries)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if current != "disposition" {
		t.Fatalf("current = %q, want disposition", current)
	}
	if position.convergence == nil || len(position.convergence.Findings) != 1 || position.convergence.Findings[0] != "F2" {
		t.Fatalf("convergence = %+v, want restored F2", position.convergence)
	}
	entries = append(entries,
		Entry{StepID: "disposition-1", State: "disposition", Outcome: "completed"},
		Entry{StepID: "disposition-1", State: "disposition", FromState: "disposition", ToState: "reviewed", Outcome: "routed"},
	)
	position, current, _, err = replay(document, accepted, entries)
	if err != nil {
		t.Fatalf("replay after the next route: %v", err)
	}
	if current != "reviewed" {
		t.Fatalf("current = %q, want reviewed", current)
	}
	if position.convergence != nil {
		t.Fatalf("convergence notice survived an ordinary routed row: %+v", position.convergence)
	}
}
