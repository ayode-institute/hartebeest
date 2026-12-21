// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"github.com/ayode-institute/hartebeest/internal/registrylink"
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
