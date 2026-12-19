// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package config

import "encoding/json"

// projectionNodes are the Hartebeest-owned nodes a sibling project must not see.
var projectionNodes = []string{"special-agents", "instructions", "capabilities", "mcp"}

// Projection returns the Blesbok-safe view of this configuration: the
// "providers" and "agents" nodes only, with the Hartebeest-owned nodes removed.
//
// D1 settled this shape: Blesbok strict-decodes its policy document and refuses
// an unknown field, so the authored file keeps the three Hartebeest nodes and a
// launch consumes this projection instead. A role's `description` is
// reader-facing metadata — it belongs beside the role in the authored file, but
// Blesbok's policy document allows only `selection` and `choices` per agent — so
// the projection drops it. Editing a purpose must never refuse a launch. The
// bytes are deterministic (encoding/json sorts map keys), which is what makes
// the recorded digest mean something across runs.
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
	filtered, err := projectAgents(document["agents"])
	if err != nil {
		return nil, refuse("projection: %v", err)
	}
	document["agents"] = filtered
	projected, err := json.Marshal(document)
	if err != nil {
		return nil, refuse("projection: %v", err)
	}
	return projected, nil
}

// gatewayAgentFields are the only agent-entry fields Blesbok's policy document
// declares. Everything else on an entry belongs to Hartebeest -- the reader-facing
// description, the permitted MCP subset, the lease allow-list, and the step's
// entry and exit schemas -- and is dropped here. Blesbok strict-decodes its
// policy, so an extra field is a refused launch.
//
// This is an allow-list on purpose. Its predecessor deleted a named set, and the
// step-contract work added `exitSchema` to the configuration without adding it to
// that set, so every step handed the gateway a field it refuses. A new field now
// has to be named here before it can reach the gateway.
var gatewayAgentFields = []string{"selection", "choices"}

// projectAgents renders the agents node the gateway may see, keeping only the
// fields the policy document declares. A malformed agents node is refused here
// rather than handed to Blesbok to discover.
func projectAgents(raw json.RawMessage) (json.RawMessage, error) {
	var agents map[string]map[string]json.RawMessage
	if err := json.Unmarshal(raw, &agents); err != nil {
		return nil, err
	}
	projected := make(map[string]map[string]json.RawMessage, len(agents))
	for name, fields := range agents {
		kept := make(map[string]json.RawMessage, len(gatewayAgentFields))
		for _, key := range gatewayAgentFields {
			if value, ok := fields[key]; ok {
				kept[key] = value
			}
		}
		projected[name] = kept
	}
	return json.Marshal(projected)
}
