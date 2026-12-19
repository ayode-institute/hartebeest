// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// documentWithAgentContracts is an otherwise valid document whose agent node is
// supplied by the caller, so a test varies exactly the contract it is about.
func documentWithAgentContracts(agentsNode string) string {
	return `{
  "providers": {
    "example": {
      "api": "chat-completions",
      "base_url": "https://provider.example/v1",
      "api_key_env": "EXAMPLE_PROVIDER_API_KEY",
      "models": {"default": {"id": "replace-with-your-model", "context_window_tokens": 131072}}
    }
  },
  "agents": ` + agentsNode + `,
  ` + defaultNodes() + `
}`
}

const plainAgents = `{
    "orchestrator": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}]},
    "implementer": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}]}
  }`

func TestParseRefusesUnknownAgentKey(t *testing.T) {
	// A node the runtime does not read is a contract that looks landed and is
	// inert. The check exists so that cannot happen silently.
	agents := `{
    "orchestrator": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}]},
    "implementer": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}], "entrySchemas": "contracts/x.json"}
  }`
	_, err := Parse([]byte(documentWithAgentContracts(agents)))
	assertRefused(t, err, "agents.implementer", `"entrySchemas"`, "unknown key", "entrySchema")
}

func TestParseRefusesNonStringSchemaPointer(t *testing.T) {
	agents := `{
    "orchestrator": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}]},
    "implementer": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}], "entrySchema": {"path": "x"}}
  }`
	_, err := Parse([]byte(documentWithAgentContracts(agents)))
	assertRefused(t, err, "agents.implementer.entrySchema", "path string")
}

func TestParseRefusesEmptySchemaPointer(t *testing.T) {
	agents := `{
    "orchestrator": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}]},
    "implementer": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}], "exitSchema": "  "}
  }`
	_, err := Parse([]byte(documentWithAgentContracts(agents)))
	assertRefused(t, err, "agents.implementer.exitSchema", "must name a file")
}

func TestParseAcceptsSchemaPointers(t *testing.T) {
	agents := `{
    "orchestrator": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}]},
    "implementer": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}],
      "entrySchema": "contracts/implementer.entry.json", "exitSchema": "contracts/implementer.exit.json"}
  }`
	cfg, err := Parse([]byte(documentWithAgentContracts(agents)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// Parse records the pointers without touching the filesystem.
	ref, ok := cfg.schemaRefs["implementer"]
	if !ok {
		t.Fatal("Parse dropped the declared pointers")
	}
	if ref.Entry != "contracts/implementer.entry.json" || ref.Exit != "contracts/implementer.exit.json" {
		t.Fatalf("pointers = %+v", ref)
	}
	if cfg.AgentSchemas("implementer").Declared() {
		t.Fatal("Parse resolved a schema; only Load may touch the filesystem")
	}
}

func TestLoadResolvesAgentSchemas(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, "orchestrator", "implementer")
	contracts := filepath.Join(dir, "contracts")
	if err := os.MkdirAll(contracts, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contracts, "entry.json"), []byte(`{"type":"object","required":["agent"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contracts, "exit.json"), []byte(`{"type":"object","required":["delivery"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	agents := `{
    "orchestrator": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}]},
    "implementer": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}],
      "entrySchema": "contracts/entry.json", "exitSchema": "contracts/exit.json"}
  }`
	path := filepath.Join(dir, "agents.json")
	writeConfigFile(t, path, documentWithAgentContracts(agents))

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	declared := cfg.AgentSchemas("implementer")
	if declared.Entry == nil || declared.Exit == nil {
		t.Fatalf("schemas not resolved: %+v", declared)
	}
	if declared.EntryPath != filepath.Join(contracts, "entry.json") {
		t.Fatalf("EntryPath = %q", declared.EntryPath)
	}
	if !declared.Declared() {
		t.Fatal("Declared() = false with both halves present")
	}
	// An agent that declares nothing keeps the old behaviour.
	if cfg.AgentSchemas("orchestrator").Declared() {
		t.Fatal("orchestrator reported a contract it never declared")
	}
}

func TestLoadRefusesMissingSchemaFile(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, "orchestrator", "implementer")
	agents := `{
    "orchestrator": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}]},
    "implementer": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}],
      "exitSchema": "contracts/absent.json"}
  }`
	path := filepath.Join(dir, "agents.json")
	writeConfigFile(t, path, documentWithAgentContracts(agents))

	_, err := Load(path)
	assertRefused(t, err, "agents.implementer.exitSchema", "contracts/absent.json")
}

func TestLoadRefusesUnenforceableSchema(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, "orchestrator", "implementer")
	contracts := filepath.Join(dir, "contracts")
	if err := os.MkdirAll(contracts, 0o755); err != nil {
		t.Fatal(err)
	}
	// A constraint this validator does not implement must be refused, never
	// ignored: ignoring it would pass a document that was never checked.
	if err := os.WriteFile(filepath.Join(contracts, "exit.json"), []byte(`{"patternProperties":{"^x":{"type":"string"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	agents := `{
    "orchestrator": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}]},
    "implementer": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}],
      "exitSchema": "contracts/exit.json"}
  }`
	path := filepath.Join(dir, "agents.json")
	writeConfigFile(t, path, documentWithAgentContracts(agents))

	_, err := Load(path)
	assertRefused(t, err, "agents.implementer.exitSchema", "unsupported schema keyword", "patternProperties")
}

func TestLoadAcceptsAUnionExitContract(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, "orchestrator", "implementer")
	contracts := filepath.Join(dir, "contracts")
	if err := os.MkdirAll(contracts, 0o755); err != nil {
		t.Fatal(err)
	}
	union := `{"anyOf":[
      {"type":"object","required":["route.archived"],"properties":{"route.archived":{"type":"object"}},"additionalProperties":false},
      {"type":"object","required":["work.abandoned"],"properties":{"work.abandoned":{"type":"object"}},"additionalProperties":false}]}`
	if err := os.WriteFile(filepath.Join(contracts, "exit.json"), []byte(union), 0o644); err != nil {
		t.Fatal(err)
	}
	agents := `{
    "orchestrator": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}]},
    "implementer": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}],
      "exitSchema": "contracts/exit.json"}
  }`
	path := filepath.Join(dir, "agents.json")
	writeConfigFile(t, path, documentWithAgentContracts(agents))

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load refused a union exit contract: %v", err)
	}
	if cfg.agentSchemas["implementer"].ExitPath == "" {
		t.Fatal("implementer carries no resolved exit contract")
	}
}

func TestDocumentWithoutContractsIsUnchanged(t *testing.T) {
	// The additive guarantee: a document written before these nodes existed
	// loads exactly as it did, and reports no contract for any agent.
	cfg, err := Parse([]byte(documentWithAgentContracts(plainAgents)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(cfg.schemaRefs) != 0 {
		t.Fatalf("schemaRefs = %v, want none", cfg.schemaRefs)
	}
	for _, agent := range cfg.Agents() {
		if cfg.AgentSchemas(agent).Declared() {
			t.Fatalf("agent %s reported a contract it never declared", agent)
		}
	}
	if strings.TrimSpace(string(cfg.Raw())) == "" {
		t.Fatal("Raw() is empty")
	}
}
