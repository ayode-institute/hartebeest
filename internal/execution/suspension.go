// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"encoding/json"
	"os"

	"github.com/ayode-institute/hartebeest/internal/registrylink"
)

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

// markTerminal moves the leaf to the finished index its terminal names — unless
// the terminal's own evidence says the work was NOT delivered.
//
// Reaching a terminal state is not delivery. #8426 reached `archived` after its
// publication was blocked (`published: false`, "no trunk write was performed"):
// the run's evidence said so, the archivist's record said so, and the leaf went
// into `_succeeded` because the harness classified on the state alone. The board
// then certified an undelivered change as delivered.
//
// The terminal's evidence decides, because the terminal is the only node that
// knows the whole walk. A terminal that declares `delivered: false` is a stop and
// belongs in the attention index; a terminal that declares nothing is classified
// by its name as before.
func markTerminal(planning planningRecord, leaf, state string, records []EvidenceRecord) {
	if delivered, declared := terminalDelivery(records); declared && !delivered {
		markSuspended(planning, leaf)
		return
	}
	if err := registrylink.Terminal(planning.RegistryRoot, leaf, state); err != nil {
		warnState("registry link: %v", err)
	}
}

// terminalDelivery reports the `delivered` boolean the terminal's evidence
// declares, and whether it declared one at all.
func terminalDelivery(records []EvidenceRecord) (bool, bool) {
	for _, record := range records {
		body, err := os.ReadFile(record.Artifact)
		if err != nil {
			continue
		}
		var probe struct {
			Delivered *bool `json:"delivered"`
		}
		if err := json.Unmarshal(body, &probe); err != nil || probe.Delivered == nil {
			continue
		}
		return *probe.Delivered, true
	}
	return false, false
}
