// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package router

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// probeCheckoutPresent requires a checkout at the run's working directory. A
// worktree has a `.git` file rather than a directory, so both are accepted.
func probeCheckoutPresent(_ context.Context, env Env) error {
	if strings.TrimSpace(env.Cwd) == "" {
		return fmt.Errorf("the run records no working directory")
	}
	info, err := os.Stat(filepath.Join(env.Cwd, ".git"))
	if err != nil {
		return fmt.Errorf("%s is not a checkout: %v", env.Cwd, err)
	}
	if info.IsDir() {
		return nil
	}
	if info.Mode().IsRegular() {
		return nil
	}
	return fmt.Errorf("%s has an unrecognised .git entry", env.Cwd)
}

// probeCheckoutClean requires no uncommitted or untracked work in the checkout:
// an implementation that starts on top of someone's uncommitted edits cannot
// prove what its checkpoint commit contains.
func probeCheckoutClean(ctx context.Context, env Env) error {
	if strings.TrimSpace(env.Cwd) == "" {
		return fmt.Errorf("the run records no working directory")
	}
	command := exec.CommandContext(ctx, "git", "-C", env.Cwd, "status", "--porcelain")
	output, err := command.Output()
	if err != nil {
		return fmt.Errorf("could not read the checkout state: %v", err)
	}
	dirty := strings.TrimSpace(string(output))
	if dirty == "" {
		return nil
	}
	lines := strings.Split(dirty, "\n")
	if len(lines) > 5 {
		lines = append(lines[:5], fmt.Sprintf("… and %d more", len(lines)-5))
	}
	return fmt.Errorf("the checkout has %d uncommitted path(s): %s", len(strings.Split(dirty, "\n")), strings.Join(lines, ", "))
}

// probePlanApproved requires an approving plan-review verdict in the run's own
// evidence history. A state may not enter implementation on a plan the reviewer
// sent back, however the edge was declared.
func probePlanApproved(_ context.Context, env Env) error {
	var artifact string
	for index := len(env.History) - 1; index >= 0; index-- {
		if env.History[index].Name == "plan-review.verdict" {
			artifact = env.History[index].Path
			break
		}
	}
	if artifact == "" {
		return fmt.Errorf("the run produced no plan-review.verdict")
	}
	document, err := readDocument(artifact)
	if err != nil {
		return fmt.Errorf("plan-review.verdict: %v", err)
	}
	value, err := lookup(document, "verdict")
	if err != nil {
		return fmt.Errorf("plan-review.verdict: %v", err)
	}
	if text, ok := value.(string); !ok || text != "approve" {
		return fmt.Errorf("the plan-review verdict is %s, not approve", render(value))
	}
	return nil
}

// planRevisionsAllowed is how many times a route may return to planning after
// its initial plan. The plan reviewer's contract allows a plan at most two
// revise cycles, but maxVisits bounds the visits to one state, not the
// plan -> review -> disposition cycle: a run can return to planning on every
// disposition without ever exhausting one state's budget. This bound makes
// "at most two revise cycles" true of the machine and not only of prose.
const planRevisionsAllowed = 2

// probePlanRevisionBudget requires a return to planning to be inside that
// budget. The run's own evidence names every plan it accepted, so the count is
// the run's record: the first plan.accepted is the initial plan and each later
// one is a return to planning.
func probePlanRevisionBudget(_ context.Context, env Env) error {
	plans := 0
	for _, item := range env.History {
		if item.Name == "plan.accepted" {
			plans++
		}
	}
	if revisions := plans - 1; plans > 0 && revisions >= planRevisionsAllowed {
		return fmt.Errorf("the plan has used %d of its %d revise cycles; accept it or abandon the route",
			revisions, planRevisionsAllowed)
	}
	return nil
}
