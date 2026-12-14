// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package config

import (
	"bytes"
	"encoding/json"
	"sort"
	"testing"
)

func TestProjectionKeepsOnlyTheSiblingNodes(t *testing.T) {
	cfg, err := Load("../../examples/agents.json")
	if err != nil {
		t.Fatal(err)
	}
	projected, err := cfg.Projection()
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(projected, &document); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(document))
	for key := range document {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) != 2 || keys[0] != "agents" || keys[1] != "providers" {
		t.Fatalf("projection carries %v, want exactly agents and providers", keys)
	}
	again, err := cfg.Projection()
	if err != nil || !bytes.Equal(projected, again) {
		t.Fatalf("projection is not deterministic: %v", err)
	}
}

func TestProjectionRefusesAMissingRequiredNode(t *testing.T) {
	cfg := &Config{raw: []byte(`{"agents":{}}`)}
	if _, err := cfg.Projection(); err == nil {
		t.Fatal("a configuration without providers projected silently")
	}
}

// A role's description is reader-facing metadata. Blesbok's policy document
// allows only selection and choices per agent, so the projection drops it — and
// an edit to a purpose cannot change the bytes Blesbok validates.
func TestProjectionDropsRoleDescriptions(t *testing.T) {
	document := func(description string) []byte {
		return []byte(`{"providers":{"p":{"api":"chat-completions"}},` +
			`"agents":{"a":{"description":"` + description + `","selection":"price","choices":[]}}}`)
	}
	projected, err := (&Config{raw: document("judges one plan")}).Projection()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(projected, []byte("description")) || bytes.Contains(projected, []byte("judges one plan")) {
		t.Fatalf("projection carries the reader-facing description: %s", projected)
	}
	var decoded struct {
		Agents map[string]map[string]json.RawMessage `json:"agents"`
	}
	if err := json.Unmarshal(projected, &decoded); err != nil {
		t.Fatal(err)
	}
	fields := decoded.Agents["a"]
	if _, ok := fields["selection"]; !ok {
		t.Fatalf("projection lost selection: %s", projected)
	}
	if _, ok := fields["description"]; ok {
		t.Fatalf("projection kept description: %s", projected)
	}

	again, err := (&Config{raw: document("a different purpose")}).Projection()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(projected, again) {
		t.Fatal("a description edit changed the policy projection")
	}
}

// The MCP servers and each role's permitted subset are Hartebeest's: Blesbok
// strict-decodes its policy document and refuses an unknown node or agent field,
// so the projection must drop both.
func TestProjectionDropsMCPFromBothLevels(t *testing.T) {
	raw := []byte(`{
  "providers": {"example": {}},
  "agents": {"implementer": {"selection": "preferred", "choices": [], "mcp": ["api-check"]}},
  "mcp": {"servers": {"api-check": {"path": "tools/api-check", "build": ["go", "build", "."]}}}
}`)
	cfg := &Config{raw: raw}
	projected, err := cfg.Projection()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(projected, []byte("mcp")) {
		t.Fatalf("projection carries an MCP node: %s", projected)
	}
}

// The lease allow-list is Hartebeest's: a sibling project's strict document
// declares selection and choices only, so the projection must not leak `leases`.
func TestProjectionDropsTheLeaseAllowList(t *testing.T) {
	cfg, err := Parse([]byte(`{
  "providers": {"example": {"api": "chat-completions", "base_url": "https://example.invalid/v1", "api_key_env": "K",
    "models": {"default": {"id": "m", "context_window_tokens": 1024}}}},
  "agents": {"implementer": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}],
    "leases": ["build:global"]}},
  "special-agents": {"route-planner": {"agent": "implementer"}},
  "instructions": {"implementer": {"packet": "implementer"}},
  "capabilities": {"catalog": "catalog.json"}
}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	projected, err := cfg.Projection()
	if err != nil {
		t.Fatalf("Projection: %v", err)
	}
	if bytes.Contains(projected, []byte("leases")) {
		t.Fatalf("the projection leaks the lease allow-list: %s", projected)
	}
}
