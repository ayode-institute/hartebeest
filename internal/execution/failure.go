// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import "errors"

// Failure classes. A state's retry budget is for the work: an agent whose
// evidence does not satisfy the machine has failed the work, and the next
// attempt should not be its seventh. A provider that closes mid-stream, a
// transport that refuses, a deliberate steer that interrupts the turn — none of
// those are the agent's failure, and charging them to the budget abandons a
// route for reasons that have nothing to do with the issue.
const (
	failureWork           = "work"
	failureInfrastructure = "infrastructure"
)

// infrastructureError marks a cause the agent's work did not produce.
type infrastructureError struct{ cause error }

func (e infrastructureError) Error() string { return e.cause.Error() }
func (e infrastructureError) Unwrap() error { return e.cause }

// infrastructure wraps a cause that belongs to the environment: a launch, a
// transport, a provider terminal frame, an idle watchdog, a deliberate
// interrupt. Everything unwrapped is the work.
func infrastructure(cause error) error {
	if cause == nil {
		return nil
	}
	return infrastructureError{cause: cause}
}

// classifyFailure names which budget a stop spends.
func classifyFailure(cause error) string {
	var marked infrastructureError
	if errors.As(cause, &marked) {
		return failureInfrastructure
	}
	return failureWork
}
