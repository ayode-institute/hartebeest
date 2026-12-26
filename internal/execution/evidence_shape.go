// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
)

// validateEvidenceShape checks each declared artifact against the shape its state
// declares: every named field present, with the declared JSON type. A malformed
// answer is refused while the agent can still fix it (#8426: a string "true"
// satisfied the exit gate and the route stopped at routing after three checks had
// passed).
func validateEvidenceShape(stepID string, contract map[string]map[string]string, records []EvidenceRecord) error {
	for name, fields := range contract {
		var artifact string
		for _, record := range records {
			if record.Name == name {
				artifact = record.Artifact
				break
			}
		}
		if artifact == "" {
			continue // parseEvidence already refuses a missing required artifact
		}
		body, err := os.ReadFile(artifact)
		if err != nil {
			return fmt.Errorf("%w: step %s evidence %q: %v", ErrExecution, stepID, name, err)
		}
		document, err := decodeContractDocument(body)
		if err != nil {
			return fmt.Errorf("%w: step %s evidence %q must be a JSON object to carry a declared shape: %v", ErrExecution, stepID, name, err)
		}
		object := document.(map[string]any)
		for field, kind := range fields {
			value, ok := object[field]
			if !ok {
				return fmt.Errorf("%w: step %s evidence %q: field %q is required by the machine and absent", ErrExecution, stepID, name, field)
			}
			if !hasJSONType(value, kind) {
				return fmt.Errorf("%w: step %s evidence %q: field %q must be a JSON %s, found %T", ErrExecution, stepID, name, field, kind, value)
			}
		}
	}
	return nil
}

// hasJSONType reports whether value is the declared JSON type.
func hasJSONType(value any, kind string) bool {
	switch kind {
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "number":
		switch value.(type) {
		case json.Number, float64:
			return true
		}
		return false
	case "integer":
		switch value := value.(type) {
		case json.Number:
			parsed, err := value.Float64()
			return err == nil && parsed == math.Trunc(parsed)
		case float64:
			return value == math.Trunc(value)
		}
		return false
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	}
	return false
}
