// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"fmt"
	"time"

	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/registrylink"
	"github.com/ayode-institute/hartebeest/internal/router"
)

// markLive publishes the leaf while its step runs.
func markLive(planning planningRecord, leaf string) {
	if err := registrylink.Live(planning.RegistryRoot, leaf); err != nil {
		warnState("registry link: %v", err)
	}
}

// clearLive removes the live mark when the step ends.
func clearLive(planning planningRecord, leaf string) {
	if err := registrylink.Clear(planning.RegistryRoot, leaf); err != nil {
		warnState("registry link: %v", err)
	}
}

// registryBucket maps a suspension reason to the index Oribi reads: a decision,
// question, failure or completion suspension is attention; a lease or
// dependency wait is waiting.
func registryBucket(reason string) registrylink.Bucket {
	switch reason {
	case ReasonLease, ReasonDependency:
		return registrylink.BucketWaiting
	default:
		return registrylink.BucketAttention
	}
}

// markSuspended moves the leaf to the attention or waiting index.
func markSuspended(planning planningRecord, leaf string, bucket registrylink.Bucket) {
	if err := registrylink.Suspend(planning.RegistryRoot, leaf, bucket); err != nil {
		warnState("registry link: %v", err)
	}
}

// markTerminal moves the leaf to the terminal index its outcome names: delivered
// is succeeded, authorised non-delivery is closed.
func markTerminal(planning planningRecord, leaf string, terminal TerminalCompletion) {
	bucket := registrylink.BucketClosed
	if terminal.Delivered {
		bucket = registrylink.BucketSucceeded
	}
	if err := registrylink.Finish(planning.RegistryRoot, leaf, bucket); err != nil {
		warnState("registry link: %v", err)
	}
}

// clearFinished removes every finished or suspended mark when the operator
// resumes or starts a new run.
func clearFinished(planning planningRecord, leaf string) {
	if err := registrylink.Clear(planning.RegistryRoot, leaf); err != nil {
		warnState("registry link: %v", err)
	}
}

// stateAllowsSuspend reports whether a state declares an in-place suspension
// edge. Its reply may omit a handoff brief because the parked decision routes
// nowhere; a non-suspending decision from the same state still owes one, checked
// once the router selects its edge.
func stateAllowsSuspend(state machine.State) bool {
	for _, edge := range state.Next {
		if edge.Suspend != nil {
			return true
		}
	}
	return false
}

// suspensionForEdge builds the runtime suspension a machine-declared suspending
// edge describes, reading its field paths from the evidence document that
// selected the edge.
func suspensionForEdge(decision router.Decision, history []router.Evidence, now func() time.Time) (Suspension, error) {
	spec := decision.Edge.Suspend
	if spec == nil {
		return Suspension{}, fmt.Errorf("%w: decision carries no suspension", ErrExecution)
	}
	if spec.Reason != machine.SuspendReasonDependency {
		return Suspension{}, fmt.Errorf("%w: suspension reason %q is not supported", ErrExecution, spec.Reason)
	}
	dependsOn, err := router.FieldValue(history, spec.Evidence, spec.DependsOn)
	if err != nil {
		return Suspension{}, fmt.Errorf("%w: suspension dependsOn: %v", ErrExecution, err)
	}
	wakeWhen, err := router.FieldValue(history, spec.Evidence, spec.WakeWhen)
	if err != nil {
		return Suspension{}, fmt.Errorf("%w: suspension wakeWhen: %v", ErrExecution, err)
	}
	dependsOn, wakeWhen, err = ValidateDependency(dependsOn, wakeWhen)
	if err != nil {
		return Suspension{}, fmt.Errorf("%w: suspension dependency: %v", ErrExecution, err)
	}
	if dependsOn == "" {
		return Suspension{}, fmt.Errorf("%w: suspension %s names no dependency", ErrExecution, spec.Evidence)
	}
	finding := ""
	if spec.Finding != "" {
		if finding, err = router.FieldValue(history, spec.Evidence, spec.Finding); err != nil {
			return Suspension{}, fmt.Errorf("%w: suspension finding: %v", ErrExecution, err)
		}
	}
	if finding == "" {
		finding = fmt.Sprintf("waiting for dependency %s to reach %s", dependsOn, wakeWhen)
	}
	if now == nil {
		now = time.Now
	}
	return Suspension{
		Reason:  ReasonDependency,
		Since:   now().UTC().Format(time.RFC3339Nano),
		Finding: finding,
		Dependency: &DependencySuspension{
			DependsOn: dependsOn,
			WakeWhen:  wakeWhen,
		},
	}, nil
}
