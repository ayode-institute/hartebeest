// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

// Issue #8474: a step that froze an api-check selection must prove it executed
// the same selection. The evidence contract is one member, `selectionDigest`,
// on an exit artifact whose JSON object names the selection; when that artifact
// also carries `scenarios`, the list must match the frozen scenario set. The
// check lives at the step, like the evidence-shape check, so an agent can
// correct its reply instead of the route stopping at routing after the work.

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"

	"github.com/ayode-institute/hartebeest/internal/route"
)

// validateSurfaceEvidence refuses a step whose frozen selection is not cited by
// its own exit evidence, or is cited with a different digest or scenario set.
func validateSurfaceEvidence(stepID string, spec *route.StepSpec, records []EvidenceRecord) error {
	if spec == nil {
		return nil
	}
	for _, record := range records {
		body, err := os.ReadFile(record.Artifact)
		if err != nil {
			return fmt.Errorf("%w: step %s evidence %q: %v", ErrExecution, stepID, record.Name, err)
		}
		var document map[string]any
		if err := json.Unmarshal(body, &document); err != nil {
			continue // not a JSON object: not the selection artifact
		}
		digest, ok := document["selectionDigest"].(string)
		if !ok {
			continue
		}
		if digest != spec.Digest {
			return fmt.Errorf("%w: step %s evidence %q records selectionDigest %s; the frozen selection is %s",
				ErrExecution, stepID, record.Name, digest, spec.Digest)
		}
		if raw, present := document["scenarios"]; present {
			list, ok := raw.([]any)
			if !ok {
				return fmt.Errorf("%w: step %s evidence %q: scenarios must be an array", ErrExecution, stepID, record.Name)
			}
			observed := make([]string, 0, len(list))
			for _, value := range list {
				scenario, ok := value.(string)
				if !ok {
					return fmt.Errorf("%w: step %s evidence %q: every scenarios member must be a string", ErrExecution, stepID, record.Name)
				}
				observed = append(observed, scenario)
			}
			if !sameScenarioSet(observed, spec.Scenarios) {
				return fmt.Errorf("%w: step %s evidence %q cites %d scenario(s); the frozen selection has %d and they must be the same set",
					ErrExecution, stepID, record.Name, len(observed), len(spec.Scenarios))
			}
		}
		return nil
	}
	return fmt.Errorf("%w: step %s freezes api-check selection %s and no exit artifact records `selectionDigest`",
		ErrExecution, stepID, spec.Digest)
}

func sameScenarioSet(left, right []string) bool {
	leftSet := map[string]bool{}
	for _, value := range left {
		leftSet[value] = true
	}
	rightSet := map[string]bool{}
	for _, value := range right {
		rightSet[value] = true
	}
	if len(leftSet) != len(rightSet) {
		return false
	}
	keys := make([]string, 0, len(leftSet))
	for value := range leftSet {
		keys = append(keys, value)
	}
	sort.Strings(keys)
	for _, value := range keys {
		if !rightSet[value] {
			return false
		}
	}
	return true
}
