// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestClassifyFailure(t *testing.T) {
	if got := classifyFailure(fmt.Errorf("the agent's evidence names a state it does not require")); got != failureWork {
		t.Fatalf("a work failure classified as %q", got)
	}
	if got := classifyFailure(infrastructure(fmt.Errorf("provider reported an error"))); got != failureInfrastructure {
		t.Fatalf("an infrastructure failure classified as %q", got)
	}
	wrapped := fmt.Errorf("state planned stopped: %w", infrastructure(errors.New("transport: connect: refused")))
	if got := classifyFailure(wrapped); got != failureInfrastructure {
		t.Fatalf("a wrapped infrastructure failure classified as %q", got)
	}
}

// The budget is spent by the work: completions plus work failures. Six provider
// errors are not six attempts at the work.
func TestRetryBudgetCountsOnlyWorkFailures(t *testing.T) {
	position := newWalk()
	for i := 0; i < 5; i++ {
		position.recordStop("planned", failureInfrastructure)
	}
	if used := position.retryBudgetUsed("planned"); used != 0 {
		t.Fatalf("five infrastructure stops spent %d of the budget", used)
	}
	position.recordStop("planned", failureWork)
	position.recordStop("planned", "")
	if used := position.retryBudgetUsed("planned"); used != 2 {
		t.Fatalf("two work failures spent %d of the budget", used)
	}
	position.visits["planned"] = 3
	if used := position.retryBudgetUsed("planned"); used != 5 {
		t.Fatalf("completions are not counted: %d", used)
	}
}

// A run whose history is mostly infrastructure failures still has its budget: it
// resumes instead of reporting an exhausted loop.
func TestInfrastructureStopsDoNotExhaustTheRoute(t *testing.T) {
	fixture := newFixture(t, []string{
		// A reply that names no evidence at all: the step stops as a work failure.
		`{"version":1,"step":"selected-1"}`,
	})
	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err == nil {
		t.Fatalf("a reply with no evidence completed: %+v", outcome)
	}
	journal, err := OpenJournal(filepath.Join(outcome.RunDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	entries := journal.Entries()
	last := entries[len(entries)-1]
	if last.Outcome != "stopped" || last.Failure != failureWork {
		t.Fatalf("the stop was not recorded as a work failure: %+v", last)
	}
	// Five more attempts the environment failed, not the work.
	for i := 0; i < 5; i++ {
		if err := journal.Append(Entry{
			RunID: last.RunID, StepID: last.StepID, State: last.State, Agent: last.Agent,
			Outcome: "stopped", Failure: failureInfrastructure,
			Reason: "provider reported an error (finish_reason: error)",
			At:     last.At,
		}); err != nil {
			t.Fatal(err)
		}
	}
	journal.Close()

	_, err = Run(context.Background(), fixture.options(outcome.RoutePath))
	if err == nil {
		return
	}
	if strings.Contains(err.Error(), "maxVisits") || strings.Contains(err.Error(), "visit(s)") {
		t.Fatalf("six infrastructure failures exhausted the route: %v", err)
	}
}
