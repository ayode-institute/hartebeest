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
	filtered, err := withoutDescriptions(document["agents"])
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

// withoutDescriptions removes the reader-facing `description` from every agent
// entry, leaving the fields the policy document declares. A malformed agents
// node is refused here rather than handed to Blesbok to discover.
func withoutDescriptions(raw json.RawMessage) (json.RawMessage, error) {
	var agents map[string]map[string]json.RawMessage
	if err := json.Unmarshal(raw, &agents); err != nil {
		return nil, err
	}
	for _, fields := range agents {
		// Blesbok's policy document declares only selection and choices; a role's
		// permitted MCP subset is Hartebeest's, not the gateway's.
		delete(fields, "description")
		delete(fields, "mcp")
		// The lease allow-list is Hartebeest's too: a sibling project's policy
		// document declares selection and choices, and an unknown field there is a
		// refused launch ("run configuration refused" — the diagnostic printed the
		// child stderr that said exactly that).
		delete(fields, "leases")
	}
	return json.Marshal(agents)
}
