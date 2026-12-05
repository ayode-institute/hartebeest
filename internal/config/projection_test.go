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
