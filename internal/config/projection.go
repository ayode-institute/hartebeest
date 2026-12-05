// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package config

import "encoding/json"

// projectionNodes are the Hartebeest-owned nodes a sibling project must not see.
var projectionNodes = []string{"special-agents", "instructions", "capabilities"}

// Projection returns the Blesbok-safe view of this configuration: the
// "providers" and "agents" nodes only, with the Hartebeest-owned nodes removed.
//
// D1 settled this shape: Blesbok strict-decodes its policy document and refuses
// an unknown field, so the authored file keeps the three Hartebeest nodes and a
// launch consumes this projection instead. The bytes are deterministic
// (encoding/json sorts map keys), which is what makes the recorded digest mean
// something across runs.
func (c *Config) Projection() ([]byte, error) {
	var document map[string]json.RawMessage
	if err := json.Unmarshal(c.raw, &document); err != nil {
		return nil, refuse("projection: %v", err)
	}
	for _, node := range projectionNodes {
		delete(document, node)
	}
	for _, required := range []string{"providers", "agents"} {
		if _, ok := document[required]; !ok {
			return nil, refuse("projection: %s is missing", required)
		}
	}
	projected, err := json.Marshal(document)
	if err != nil {
		return nil, refuse("projection: %v", err)
	}
	return projected, nil
}
