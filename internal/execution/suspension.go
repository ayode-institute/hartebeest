// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import "github.com/ayode-institute/hartebeest/internal/registrylink"

// The run writer owns the registry's link indexes. `_live` marks a running step;
// `_suspended`/`_succeeded` mark a finished route until the operator
// acknowledges it. A link failure is logged, never a reason to refuse the run:
// the leaf's rows remain the authority.

// markLive publishes the leaf while its step runs.
func markLive(planning planningRecord, leaf string) {
	if err := registrylink.Live(planning.RegistryRoot, leaf); err != nil {
		warnState("registry link: %v", err)
	}
}

// clearLive removes the live mark when the step ends.
func clearLive(planning planningRecord, leaf string) {
	if err := registrylink.ClearLive(planning.RegistryRoot, leaf); err != nil {
		warnState("registry link: %v", err)
	}
}

// markSuspended moves the leaf to the attention index.
func markSuspended(planning planningRecord, leaf string) {
	if err := registrylink.Suspended(planning.RegistryRoot, leaf); err != nil {
		warnState("registry link: %v", err)
	}
}

// markSucceeded moves the leaf to the completed index.
func markSucceeded(planning planningRecord, leaf string) {
	if err := registrylink.Succeeded(planning.RegistryRoot, leaf); err != nil {
		warnState("registry link: %v", err)
	}
}

// clearFinished removes both finished marks when the operator resumes or starts
// a new run.
func clearFinished(planning planningRecord, leaf string) {
	if err := registrylink.ClearFinished(planning.RegistryRoot, leaf); err != nil {
		warnState("registry link: %v", err)
	}
}

// markTerminal moves the leaf to the finished index its terminal names.
func markTerminal(planning planningRecord, leaf, state string) {
	if err := registrylink.Terminal(planning.RegistryRoot, leaf, state); err != nil {
		warnState("registry link: %v", err)
	}
}
