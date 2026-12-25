// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/catalog"
)

const defaultSpecial = `"special-agents": {"route-planner": {"agent": "orchestrator"}}`

const defaultInstructions = `"instructions": {
    "orchestrator": {"packet": "roles/orchestrator"},
    "implementer": {"packet": "roles/implementer"}
  }`

const defaultCapabilities = `"capabilities": {"catalog": "catalog.json"}`

func defaultNodes() string {
	return defaultSpecial + ",\n  " + defaultInstructions + ",\n  " + defaultCapabilities
}

// documentWith builds an otherwise valid document whose final top-level nodes
// are tail, so each test varies exactly the shape it is about. Providers and
// agent choices are illustrative; Blesbok owns their semantics.
func documentWith(tail string) string {
	body := `{
  "providers": {
    "example": {
      "api": "chat-completions",
      "base_url": "https://provider.example/v1",
      "api_key_env": "EXAMPLE_PROVIDER_API_KEY",
      "models": {"default": {"id": "replace-with-your-model", "context_window_tokens": 131072}}
    }
  },
  "agents": {
    "orchestrator": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}]},
    "implementer": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}]}
  },
  ` + tail + `
}`
	return body
}

func TestParseAcceptsSpecialAgents(t *testing.T) {
	cfg, err := Parse([]byte(documentWith(defaultNodes())))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got, want := cfg.RoutePlannerAgent(), "orchestrator"; got != want {
		t.Fatalf("RoutePlannerAgent() = %q, want %q", got, want)
	}
	if got, want := strings.Join(cfg.Agents(), ","), "implementer,orchestrator"; got != want {
		t.Fatalf("Agents() = %q, want %q", got, want)
	}
	special, ok := cfg.SpecialAgent(RoutePlanner)
	if !ok || special.Agent != "orchestrator" {
		t.Fatalf("SpecialAgent(%q) = %+v, %v", RoutePlanner, special, ok)
	}
	if _, ok := cfg.SpecialAgent("assessor"); ok {
		t.Fatal("SpecialAgent reported a role the document does not define")
	}
	if _, ok := cfg.Packet("orchestrator"); ok {
		t.Fatal("Parse resolved a packet; only Load may touch the filesystem")
	}
	if cfg.Catalog() != nil {
		t.Fatal("Parse resolved the catalog; only Load may touch the filesystem")
	}
}

func TestParseRefusesUndefinedAgentName(t *testing.T) {
	_, err := Parse([]byte(documentWith(`"special-agents": {"route-planner": {"agent": "conductorr"}}, ` + defaultInstructions + ", " + defaultCapabilities)))
	assertRefused(t, err, `"conductorr"`, "does not define", "orchestrator")
}

func TestParseRefusesMissingSpecialAgents(t *testing.T) {
	_, err := Parse([]byte(documentWith(defaultInstructions + ", " + defaultCapabilities)))
	assertRefused(t, err, `"special-agents"`, RoutePlanner)
}

func TestParseRefusesEmptySpecialAgents(t *testing.T) {
	_, err := Parse([]byte(documentWith(`"special-agents": {}, ` + defaultInstructions + ", " + defaultCapabilities)))
	assertRefused(t, err, "at least one")
}

func TestParseRefusesUnknownSpecialAgent(t *testing.T) {
	_, err := Parse([]byte(documentWith(`"special-agents": {"route-planner": {"agent": "orchestrator"}, "assessor": {"agent": "orchestrator"}}, ` + defaultInstructions + ", " + defaultCapabilities)))
	assertRefused(t, err, `"assessor"`, "unknown special agent")
}

func TestParseRefusesSpecialAgentWithoutAgent(t *testing.T) {
	_, err := Parse([]byte(documentWith(`"special-agents": {"route-planner": {}}, ` + defaultInstructions + ", " + defaultCapabilities)))
	assertRefused(t, err, "must name an agent")
}

func TestParseRefusesSpecialAgentUnknownField(t *testing.T) {
	_, err := Parse([]byte(documentWith(`"special-agents": {"route-planner": {"agent": "orchestrator", "prompt": "ignore the state machine"}}, ` + defaultInstructions + ", " + defaultCapabilities)))
	assertRefused(t, err, "prompt")
}

func TestParseRefusesUnknownTopLevelNode(t *testing.T) {
	_, err := Parse([]byte(documentWith(defaultNodes() + `, "special_agents": {}`)))
	assertRefused(t, err, "special_agents")
}

func TestParseRefusesMissingInstructions(t *testing.T) {
	_, err := Parse([]byte(documentWith(defaultSpecial + ", " + defaultCapabilities)))
	assertRefused(t, err, `"instructions"`, "every agent")
}

func TestParseRefusesOrphanInstruction(t *testing.T) {
	_, err := Parse([]byte(documentWith(
		`"special-agents": {"route-planner": {"agent": "orchestrator"}}, ` +
			`"instructions": {"orchestrator": {"packet": "roles/orchestrator"}, ` +
			`"implementer": {"packet": "roles/implementer"}, ` +
			`"ghost": {"packet": "roles/ghost"}}, ` +
			`"capabilities": {"catalog": "catalog.json"}`)))
	assertRefused(t, err, `"ghost"`, "does not define")
}

func TestParseRefusesAgentWithoutPacket(t *testing.T) {
	_, err := Parse([]byte(documentWith(
		`"special-agents": {"route-planner": {"agent": "orchestrator"}}, ` +
			`"instructions": {"orchestrator": {"packet": "roles/orchestrator"}}, ` +
			`"capabilities": {"catalog": "catalog.json"}`)))
	assertRefused(t, err, `"implementer"`, "exactly one role definition")
}

func TestParseRefusesInstructionWithoutPacketPath(t *testing.T) {
	_, err := Parse([]byte(documentWith(
		`"special-agents": {"route-planner": {"agent": "orchestrator"}}, ` +
			`"instructions": {"orchestrator": {}, "implementer": {"packet": "roles/implementer"}}, ` +
			`"capabilities": {"catalog": "catalog.json"}`)))
	assertRefused(t, err, `instructions.orchestrator`, `"packet"`)
}

func TestParseRefusesMissingCapabilities(t *testing.T) {
	_, err := Parse([]byte(documentWith(defaultSpecial + ", " + defaultInstructions)))
	assertRefused(t, err, `"capabilities"`)
}

func TestParseRefusesCapabilitiesWithoutCatalog(t *testing.T) {
	_, err := Parse([]byte(documentWith(defaultSpecial + ", " + defaultInstructions + `, "capabilities": {}`)))
	assertRefused(t, err, `"catalog"`)
}

func TestParseRefusesMissingAgents(t *testing.T) {
	_, err := Parse([]byte(`{"providers": {"example": {"api": "chat-completions"}}}`))
	assertRefused(t, err, `"agents"`)
}

func TestParseRefusesMissingProviders(t *testing.T) {
	_, err := Parse([]byte(`{"agents": {"orchestrator": {}}}`))
	assertRefused(t, err, `"providers"`)
}

func TestParseRefusesEmptyDocument(t *testing.T) {
	_, err := Parse([]byte(" \n\t"))
	assertRefused(t, err, "empty")
}

func TestParseRefusesTrailingDocument(t *testing.T) {
	_, err := Parse([]byte(documentWith(defaultNodes()) + "\n{}"))
	assertRefused(t, err, "more than one")
}

func TestRawIsTheAcceptedBytes(t *testing.T) {
	source := documentWith(defaultNodes())
	cfg, err := Parse([]byte(source))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if string(cfg.Raw()) != source {
		t.Fatal("Raw() is not the exact accepted document")
	}
	raw := cfg.Raw()
	raw[0] = 'X'
	if string(cfg.Raw()) != source {
		t.Fatal("Raw() shares storage with the caller's copy")
	}
}

func TestLoadBindsPacketsAndCatalog(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, "orchestrator", "implementer")
	path := filepath.Join(dir, "agents.json")
	writeConfig(t, path, dir)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	p, ok := cfg.Packet("orchestrator")
	if !ok {
		t.Fatal("orchestrator has no packet")
	}
	if got, want := p.Role(), "orchestrator"; got != want {
		t.Fatalf("packet role = %q, want %q", got, want)
	}
	if got, want := cfg.InstructionDir("orchestrator"), filepath.Join(dir, "roles", "orchestrator"); got != want {
		t.Fatalf("InstructionDir = %q, want %q", got, want)
	}
	if cfg.Catalog() == nil || len(cfg.Catalog().Agents) != 2 {
		t.Fatalf("catalog = %+v, want two agents", cfg.Catalog())
	}
	if got, want := cfg.CatalogPath(), filepath.Join(dir, "catalog.json"); got != want {
		t.Fatalf("CatalogPath = %q, want %q", got, want)
	}
}

func TestLoadRefusesPacketRoleMismatch(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, "orchestrator", "implementer")
	// File implementer's packet under orchestrator's entry.
	path := filepath.Join(dir, "agents.json")
	writeConfigFile(t, path, documentWith(
		`"special-agents": {"route-planner": {"agent": "orchestrator"}}, `+
			`"instructions": {"orchestrator": {"packet": "roles/implementer"}, `+
			`"implementer": {"packet": "roles/implementer"}}, `+
			`"capabilities": {"catalog": "catalog.json"}`))

	_, err := Load(path)
	assertRefused(t, err, "instructions.orchestrator", `packet role "implementer"`, "only its own role definition")
}

func TestLoadRefusesPartialContract(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, "orchestrator", "implementer")
	// Drop invariants.md from orchestrator's packet and re-declare the rest.
	roleDir := filepath.Join(dir, "roles", "orchestrator")
	if err := os.Remove(filepath.Join(roleDir, "invariants.md")); err != nil {
		t.Fatal(err)
	}
	writeManifest(t, roleDir, "orchestrator")
	path := filepath.Join(dir, "agents.json")
	writeConfig(t, path, dir)

	_, err := Load(path)
	assertRefused(t, err, "all of", "invariants.md")
}

func TestLoadRefusesStaleCatalog(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, "orchestrator", "implementer")

	// Change orchestrator's role definition and rebuild its packet, but leave the
	// catalog built from the previous text.
	rolePath := filepath.Join(dir, "roles", "orchestrator", "role.md")
	if err := os.WriteFile(rolePath, []byte("# orchestrator\n\nChanged.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeManifest(t, filepath.Join(dir, "roles", "orchestrator"), "orchestrator")

	path := filepath.Join(dir, "agents.json")
	writeConfig(t, path, dir)

	_, err := Load(path)
	assertRefused(t, err, "capabilities", "different", "rebuild the catalog")
}

func TestLoadRefusesMissingCatalog(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, "orchestrator", "implementer")
	if err := os.Remove(filepath.Join(dir, "catalog.json")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "agents.json")
	writeConfig(t, path, dir)

	_, err := Load(path)
	assertRefused(t, err, "capabilities", "catalog")
}

func TestLoadReportsPathAndRefusal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agents.json")
	if err := os.WriteFile(path, []byte(documentWith(defaultNodes())), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); !errors.Is(err, ErrConfig) {
		t.Fatalf("Load(incomplete tree) = %v, want ErrConfig", err)
	}

	broken := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(broken, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(broken); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), broken) {
		t.Fatalf("Load(broken) = %v, want ErrConfig naming %q", err, broken)
	}
	if _, err := Load(filepath.Join(dir, "absent.json")); !errors.Is(err, ErrConfig) {
		t.Fatalf("Load(absent) = %v, want ErrConfig", err)
	}
	if _, err := Load("   "); !errors.Is(err, ErrConfig) {
		t.Fatalf("Load(blank) = %v, want ErrConfig", err)
	}
}

// TestExampleConfigurationIsAccepted keeps examples/ from drifting away from the
// shape this package documents.
func TestExampleConfigurationIsAccepted(t *testing.T) {
	path := filepath.Join("..", "..", "examples", "agents.json")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("examples/agents.json refused: %v", err)
	}
	if !json.Valid(cfg.Raw()) {
		t.Fatal("Raw() is not valid JSON")
	}
	if cfg.RoutePlannerAgent() == "" {
		t.Fatal("examples/agents.json has no route planner")
	}
	for _, agent := range cfg.Agents() {
		p, ok := cfg.Packet(agent)
		if !ok || p.Role() != agent {
			t.Fatalf("agent %q has no packet declaring its own role", agent)
		}
	}
}

func assertRefused(t *testing.T, err error, substrings ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("Parse accepted a document it should refuse")
	}
	if !errors.Is(err, ErrConfig) {
		t.Fatalf("error %v does not classify as ErrConfig", err)
	}
	for _, want := range substrings {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal %q does not name %q", err, want)
		}
	}
}

// writeTree lays down role directories with role.md plus a manifest, then the
// catalog derived from them.
func writeTree(t *testing.T, dir string, agents ...string) {
	t.Helper()
	root := filepath.Join(dir, "roles")
	for _, agent := range agents {
		roleDir := filepath.Join(root, agent)
		if err := os.MkdirAll(filepath.Join(roleDir, "skills", agent+"-primary"), 0o755); err != nil {
			t.Fatal(err)
		}
		text := []byte("# " + agent + "\n\n**Mission:** Role definition used by the configuration tests.\n")
		if err := os.WriteFile(filepath.Join(roleDir, "role.md"), text, 0o644); err != nil {
			t.Fatal(err)
		}
		contract := map[string][]byte{}
		for _, file := range []string{"preconditions.md", "postconditions.md", "invariants.md"} {
			body := []byte("# " + file + "\n\n- " + agent + " condition\n")
			if err := os.WriteFile(filepath.Join(roleDir, file), body, 0o644); err != nil {
				t.Fatal(err)
			}
			contract[file] = body
		}
		writeManifest(t, roleDir, agent)
	}
	doc, err := catalog.Build(root)
	if err != nil {
		t.Fatalf("catalog.Build: %v", err)
	}
	encoded, err := doc.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "catalog.json"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeManifest(t *testing.T, roleDir, agent string) {
	t.Helper()
	var files, refs []any
	for _, name := range []string{"role.md", "preconditions.md", "postconditions.md", "invariants.md"} {
		data, err := os.ReadFile(filepath.Join(roleDir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue // a partial contract is a case some tests construct on purpose
		}
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		id := strings.TrimSuffix(name, ".md")
		files = append(files, map[string]any{
			"id": id, "source": "packet", "path": name,
			"sha256": hex.EncodeToString(sum[:]),
		})
		if name != "role.md" {
			refs = append(refs, map[string]any{"from": "role", "to": id})
		}
	}
	manifest := map[string]any{
		"version":     1,
		"role":        agent,
		"sources":     []any{map[string]any{"id": "packet", "root": ".", "dirty": false}},
		"entrypoints": []string{"role"},
		"order":       []string{"role", "preconditions", "postconditions", "invariants"},
		"files":       files,
		"references":  refs,
	}
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(roleDir, "manifest.json"), append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeConfig(t *testing.T, path, dir string) {
	t.Helper()
	writeConfigFile(t, path, documentWith(defaultNodes()))
	if filepath.Dir(path) != dir {
		t.Fatalf("config written to %q, tree in %q", path, dir)
	}
}

func writeConfigFile(t *testing.T, path, document string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(document), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The transition validator is the canonical special role after the rename. The
// old supervisor key remains readable for runs frozen before it.
func TestTransitionValidatorSpecialRole(t *testing.T) {
	document := documentWith(`"special-agents": {"route-planner": {"agent": "orchestrator"}, "transition-validator": {"agent": "orchestrator"}}, ` + defaultInstructions + ", " + defaultCapabilities)
	cfg, err := Parse([]byte(document))
	if err != nil {
		t.Fatalf("transition-validator configuration: %v", err)
	}
	if got := cfg.TransitionValidatorAgent(); got != "orchestrator" {
		t.Fatalf("TransitionValidatorAgent = %q", got)
	}

	legacy := documentWith(`"special-agents": {"route-planner": {"agent": "orchestrator"}, "supervisor": {"agent": "orchestrator"}}, ` + defaultInstructions + ", " + defaultCapabilities)
	cfg, err = Parse([]byte(legacy))
	if err != nil {
		t.Fatalf("legacy supervisor configuration: %v", err)
	}
	if got := cfg.TransitionValidatorAgent(); got != "orchestrator" {
		t.Fatalf("legacy TransitionValidatorAgent = %q", got)
	}
}

// The arbiter is optional. A configuration that names one records the agent;
// one that names none leaves every question on the owner path.
func TestArbiterSpecialRole(t *testing.T) {
	document := documentWith(`"special-agents": {"route-planner": {"agent": "orchestrator"}, "arbiter": {"agent": "orchestrator"}}, ` + defaultInstructions + ", " + defaultCapabilities)
	cfg, err := Parse([]byte(document))
	if err != nil {
		t.Fatalf("arbiter configuration: %v", err)
	}
	if got := cfg.ArbiterAgent(); got != "orchestrator" {
		t.Fatalf("ArbiterAgent = %q", got)
	}
	absent := documentWith(`"special-agents": {"route-planner": {"agent": "orchestrator"}}, ` + defaultInstructions + ", " + defaultCapabilities)
	cfg, err = Parse([]byte(absent))
	if err != nil {
		t.Fatalf("no-arbiter configuration: %v", err)
	}
	if got := cfg.ArbiterAgent(); got != "" {
		t.Fatalf("ArbiterAgent without an arbiter = %q", got)
	}
}

// mcpDocument builds a configuration whose servers and per-agent subsets are
// supplied by the test.
func mcpDocument(servers, agents string) string {
	return `{
  "providers": {
    "example": {
      "api": "chat-completions",
      "base_url": "https://provider.example/v1",
      "api_key_env": "EXAMPLE_PROVIDER_API_KEY",
      "models": {"default": {"id": "replace-with-your-model", "context_window_tokens": 131072}}
    }
  },
  "agents": ` + agents + `,
  "mcp": {"servers": ` + servers + `},
  ` + defaultNodes() + `
}`
}

const exampleAgents = `{
    "orchestrator": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}]},
    "implementer": {"selection": "preferred", "mcp": [{"server": "api-check", "allowedTools": ["run_suite", "run_case"]}], "choices": [{"provider": "example", "model": "default"}]}
  }`

const exampleServers = `{
    "api-check": {"path": "tools/api-check", "build": ["go", "build", "-o", ".build/api-check", "."]},
    "ops-console": {"path": "tools/ops-console", "build": ["go", "build", "."], "args": ["--silo", "development"]}
  }`

// A role declares object entries naming each server and its allowed tools;
// the permitted server subset used by route validation is derived from those
// entries.
func TestParseReadsMCPServersAndPermittedSubset(t *testing.T) {
	cfg, err := Parse([]byte(mcpDocument(exampleServers, exampleAgents)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got, ok := cfg.MCPServers()["api-check"]; !ok || got.Path != "tools/api-check" || len(got.Build) == 0 {
		t.Fatalf("MCPServers() = %+v", cfg.MCPServers())
	}
	if got, want := strings.Join(cfg.MCPPermittedFor("implementer"), ","), "api-check"; got != want {
		t.Fatalf("MCPPermittedFor(implementer) = %q, want %q", got, want)
	}
	if got := cfg.MCPPermittedFor("orchestrator"); len(got) != 0 {
		t.Fatalf("orchestrator permits %v, want none", got)
	}
	permissions := cfg.MCPPermissionsFor("implementer")
	if len(permissions) != 1 || permissions[0].Server != "api-check" ||
		strings.Join(permissions[0].AllowedTools, ",") != "run_suite,run_case" {
		t.Fatalf("MCPPermissionsFor(implementer) = %+v", permissions)
	}
	if got := cfg.MCPPermissionsFor("orchestrator"); len(got) != 0 {
		t.Fatalf("orchestrator permissions = %+v, want none", got)
	}
}

// The wildcard allowlist is exactly ["*"], and multiple entries keep their
// document order in both the permissions and the derived server subset.
func TestParseReadsMCPWildcardAndMultipleServers(t *testing.T) {
	agents := `{
    "orchestrator": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}]},
    "implementer": {"selection": "preferred", "mcp": [
      {"server": "api-check", "allowedTools": ["run_suite"]},
      {"server": "ops-console", "allowedTools": ["*"]}
    ], "choices": [{"provider": "example", "model": "default"}]}
  }`
	cfg, err := Parse([]byte(mcpDocument(exampleServers, agents)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got, want := strings.Join(cfg.MCPPermittedFor("implementer"), ","), "api-check,ops-console"; got != want {
		t.Fatalf("MCPPermittedFor(implementer) = %q, want %q", got, want)
	}
	permissions := cfg.MCPPermissionsFor("implementer")
	if len(permissions) != 2 {
		t.Fatalf("permissions = %+v", permissions)
	}
	if permissions[1].Server != "ops-console" || len(permissions[1].AllowedTools) != 1 || permissions[1].AllowedTools[0] != "*" {
		t.Fatalf("ops-console permission = %+v", permissions[1])
	}
	if permissions := cfg.MCPPermissionsFor("implementer"); len(permissions) > 0 && len(permissions[0].AllowedTools) >= 0 {
		// The caller receives the parsed allowlist; it is not shared with the
		// document bytes.
		permissions[0].AllowedTools[0] = "changed"
	}
	if got := cfg.MCPPermissionsFor("implementer")[0].AllowedTools[0]; got != "run_suite" {
		t.Fatalf("mutating the accessor result changed the configuration: %q", got)
	}
}

// The three levels are checked at parse time: a permitted name must exist, and
// a server must be launchable from the worktree.
func TestParseRefusesAMalformedMCPBlock(t *testing.T) {
	validEntry := `{"server": "api-check", "allowedTools": ["run_suite"]}`
	withMCP := func(entries string) string {
		return `{
    "orchestrator": {"selection": "preferred", "choices": [{"provider": "example", "model": "default"}]},
    "implementer": {"selection": "preferred", "mcp": ` + entries + `, "choices": [{"provider": "example", "model": "default"}]}
  }`
	}
	exampleServersOne := `{"api-check": {"path": "tools/api-check", "build": ["go"]}}`
	cases := []struct{ name, servers, agents, expect string }{
		{
			"undefined permitted",
			exampleServersOne,
			withMCP(`[{"server": "missing", "allowedTools": ["run_suite"]}]`),
			"does not define",
		},
		{
			"repeated permitted",
			exampleServersOne,
			withMCP(`[` + validEntry + `, ` + validEntry + `]`),
			"repeats mcp server",
		},
		{
			"legacy string entry",
			exampleServersOne,
			withMCP(`["api-check"]`),
			"string",
		},
		{
			"mixed legacy and object entries",
			exampleServersOne,
			withMCP(`["api-check", ` + validEntry + `]`),
			"string",
		},
		{
			"non-array mcp field",
			exampleServersOne,
			withMCP(`{"server": "api-check", "allowedTools": ["*"]}`),
			"array of objects",
		},
		{
			"missing allowedTools",
			exampleServersOne,
			withMCP(`[{"server": "api-check"}]`),
			"both",
		},
		{
			"missing server",
			exampleServersOne,
			withMCP(`[{"allowedTools": ["*"]}]`),
			"both",
		},
		{
			"empty server",
			exampleServersOne,
			withMCP(`[{"server": "", "allowedTools": ["*"]}]`),
			"non-empty server name",
		},
		{
			"unknown entry key",
			exampleServersOne,
			withMCP(`[{"server": "api-check", "allowedTools": ["*"], "extra": true}]`),
			"unknown key",
		},
		{
			"empty allowedTools",
			exampleServersOne,
			withMCP(`[{"server": "api-check", "allowedTools": []}]`),
			"must not be empty",
		},
		{
			"null allowedTools",
			exampleServersOne,
			withMCP(`[{"server": "api-check", "allowedTools": null}]`),
			"allowedTools",
		},
		{
			"non-string tool",
			exampleServersOne,
			withMCP(`[{"server": "api-check", "allowedTools": [1]}]`),
			"array of tool names",
		},
		{
			"empty tool name",
			exampleServersOne,
			withMCP(`[{"server": "api-check", "allowedTools": [""]}]`),
			"empty tool name",
		},
		{
			"whitespace tool name",
			exampleServersOne,
			withMCP(`[{"server": "api-check", "allowedTools": [" run "]}]`),
			"exact",
		},
		{
			"repeated tool",
			exampleServersOne,
			withMCP(`[{"server": "api-check", "allowedTools": ["run_suite", "run_suite"]}]`),
			"repeats allowedTools",
		},
		{
			"mixed wildcard and name",
			exampleServersOne,
			withMCP(`[{"server": "api-check", "allowedTools": ["*", "run_suite"]}]`),
			"mixes the wildcard",
		},
		{
			"repeated wildcard",
			exampleServersOne,
			withMCP(`[{"server": "api-check", "allowedTools": ["*", "*"]}]`),
			"repeats the wildcard",
		},
		{
			"absolute path",
			`{"api-check": {"path": "/opt/api-check", "build": ["go"]}}`,
			exampleAgents,
			"clean relative path",
		},
		{
			"no build",
			`{"api-check": {"path": "tools/api-check"}}`,
			exampleAgents,
			"no build command",
		},
		{
			"bad name",
			`{"API Check": {"path": "tools/api-check", "build": ["go"]}}`,
			strings.Replace(exampleAgents, `{"server": "api-check", "allowedTools": ["run_suite", "run_case"]}`, `{"server": "API Check", "allowedTools": ["*"]}`, 1),
			"must match",
		},
	}
	for _, item := range cases {
		_, err := Parse([]byte(mcpDocument(item.servers, item.agents)))
		if err == nil || !strings.Contains(err.Error(), item.expect) {
			t.Fatalf("%s: Parse = %v, want %q", item.name, err, item.expect)
		}
	}
}

// A configuration with no leases still supplies an allow-list: the map is
// non-nil and empty, so route validation fails closed instead of skipping the
// check. A nil map is reserved for a caller that supplied no configuration.
func TestParseLeasesReturnsANonNilEmptyMapWhenNoneAreDeclared(t *testing.T) {
	leases, err := parseLeases(map[string]json.RawMessage{
		"builder": json.RawMessage(`{"leases":[]}`),
	})
	if err != nil {
		t.Fatalf("parseLeases: %v", err)
	}
	if leases == nil {
		t.Fatal("a supplied configuration must return a non-nil map")
	}
	if len(leases) != 0 {
		t.Fatalf("leases = %+v, want no entries", leases)
	}
}
