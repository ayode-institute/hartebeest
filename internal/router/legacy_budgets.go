// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package router

import (
	"context"
	"fmt"
)

// Legacy step-budget probes for machine documents frozen before client-declared
// step budgets existed. New machines declare their own "budgets" and reference
// them as "budget:<id>"; these names remain only so accepted routes can finish.
// Phase 4 removes this compatibility path (see issue #8935).
const (
	legacyPlanRevisionsAllowed = 4
	legacyRouteCyclesAllowed   = 6
)

var legacyProbes = map[string]Probe{
	"plan-revision-budget": probeLegacyPlanRevisionBudget,
	"route-cycle-budget":   probeLegacyRouteCycleBudget,
}

func probeLegacyRouteCycleBudget(_ context.Context, env Env) error {
	dispositions := 0
	for _, item := range env.History {
		if item.Name == "findings.disposed" {
			dispositions++
		}
	}
	if dispositions >= legacyRouteCyclesAllowed {
		return fmt.Errorf("the route has spent %d of its %d review cycles; a decision owner must accept the work, cut a new route, or abandon — another review cycle is not progress",
			dispositions, legacyRouteCyclesAllowed)
	}
	return nil
}

func probeLegacyPlanRevisionBudget(_ context.Context, env Env) error {
	plans := 0
	for _, item := range env.History {
		if item.Name == "plan.accepted" {
			plans++
		}
	}
	if revisions := plans - 1; plans > 0 && revisions >= legacyPlanRevisionsAllowed {
		return fmt.Errorf("the plan has used %d of its %d revise cycles; accept it or abandon the route",
			revisions, legacyPlanRevisionsAllowed)
	}
	return nil
}
