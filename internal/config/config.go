// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package config loads and validates a Hartebeest configuration document.
//
// A Hartebeest configuration is a Blesbok/Klipspringer agents.json document with
// three Hartebeest-owned top-level nodes declared beside "providers" and
// "agents":
//
//	special-agents  the ordinary agent that fills a special role (route-planner,
//	                which plans across the whole fleet and therefore reads the
//	                entire capability catalog; transition-validator, which
//	                judges a state transition)
//	instructions    one packet per ordinary agent: the single role definition
//	                that agent is allowed to launch with
//	capabilities    the catalog path the special agents read
//
// Nothing is inlined. Contents live in packets and in the derived catalog, and
// every reference is checked before a process starts: a special agent's agent
// name must exist, every instruction entry must belong to a defined agent and
// declare that agent as its role, and the catalog must have been built from the
// same role definitions the packets carry.
//
// Provider and model semantics remain Blesbok's authority. This package checks
// the facts Hartebeest depends on and refuses everything else loudly.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/ayode-institute/hartebeest/internal/catalog"
	"github.com/ayode-institute/hartebeest/internal/packet"
	"github.com/ayode-institute/hartebeest/internal/schema"
)

// AgentSchema is one agent's declared step contract: what the step may be
// handed on entry, and what it must produce before its exit is accepted. Both
// halves are optional; an agent that declares neither keeps the behaviour it
// had before the node existed.
type AgentSchema struct {
	Entry     *schema.Schema
	Exit      *schema.Schema
	EntryPath string
	ExitPath  string
}

// Declared reports whether either half of the contract exists.
func (s AgentSchema) Declared() bool { return s.Entry != nil || s.Exit != nil }

// agentSchemaRef is the pointer pair as the document writes it.
type agentSchemaRef struct {
	Entry string
	Exit  string
}

// ErrConfig classifies every document Hartebeest refuses, so a caller can
// report a load failure without inspecting the message.
var ErrConfig = errors.New("configuration refused")

// RoutePlanner is the special role that plans a route through the state machine.
const RoutePlanner = "route-planner"

// TransitionValidator is the special role a state-transition hook may launch to
// judge an answer. It is OPTIONAL: a configuration that names no transition
// validator runs the deterministic reply validator, which is what every route did
// before this role existed. A hook that names one the configuration does not
// declare is refused, so a routing mistake cannot silently fall back to a
// different judge.
const TransitionValidator = "transition-validator"

// Arbiter is the special role Hartebeest may launch to answer a step's question
// independently. It is OPTIONAL: a configuration that names no arbiter sends
// every question directly to the owner. An arbiter is never a step agent and is
// never admitted by the state machine.
const Arbiter = "arbiter"

// LegacySupervisor is the role's pre-rename key. It is accepted only so a run
// frozen before the rename can still be resumed; a new configuration should use
// TransitionValidator.
const LegacySupervisor = "supervisor"

// MaxDocumentBytes bounds the configuration document Hartebeest will read.
const MaxDocumentBytes = 8 << 20

// knownSpecialAgents is closed on purpose. A misspelled or not-yet-supported
// special role is refused rather than ignored, because a configuration that
// silently loses its planner would look identical to one that has none.
var knownSpecialAgents = map[string]bool{RoutePlanner: true, TransitionValidator: true, Arbiter: true, LegacySupervisor: true}

// SpecialAgent names the ordinary agent that fills a special role.
type SpecialAgent struct {
	Agent string `json:"agent"`
}

// InstructionRef names one agent's packet directory.
type InstructionRef struct {
	Packet string `json:"packet"`
}

// CapabilitiesRef names the catalog the special agents read.
type CapabilitiesRef struct {
	Catalog string `json:"catalog"`
}

// document is the accepted shape. Decoding is strict, so an unknown top-level
// node is refused instead of being dropped.
type document struct {
	Providers     map[string]json.RawMessage `json:"providers"`
	Agents        map[string]json.RawMessage `json:"agents"`
	SpecialAgents map[string]json.RawMessage `json:"special-agents"`
	Instructions  map[string]json.RawMessage `json:"instructions"`
	Capabilities  json.RawMessage            `json:"capabilities"`
	MCP           json.RawMessage            `json:"mcp"`
}

// Config is a validated configuration document. Load additionally resolves and
// checks every referenced packet and the catalog; Parse stops at the document.
type Config struct {
	path    string
	raw     []byte
	agents  []string
	special map[string]SpecialAgent

	// Declared by the document, resolved relative to it by Load.
	instructionDirs map[string]string
	catalogPath     string
	catalogFile     string
	mcp             MCP
	leases          map[string][]string

	// Declared per agent by the document; resolved and parsed by Load.
	schemaRefs   map[string]agentSchemaRef
	agentSchemas map[string]AgentSchema

	packets map[string]*packet.Packet
	catalog *catalog.Catalog
}

// mcpServerName is the shape a server name must have: it becomes part of a tool
// name an agent sees, so it stays lower-case and hyphenated.
var mcpServerName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConfig, fmt.Sprintf(format, args...))
}

// Parse validates one configuration document without touching the filesystem.
// The returned Config retains the exact accepted bytes, because a launch must
// consume the same document that was validated. Packet and catalog accessors
// report absence until Load has resolved them.
func Parse(raw []byte) (*Config, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, refuse("configuration is empty")
	}
	if len(raw) > MaxDocumentBytes {
		return nil, refuse("configuration exceeds %d bytes", MaxDocumentBytes)
	}
	var doc document
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&doc); err != nil {
		return nil, refuse("configuration is not a valid document: %v", err)
	}
	if err := expectEndOfDocument(decoder); err != nil {
		return nil, err
	}
	if len(doc.Providers) == 0 {
		return nil, refuse(`configuration must define at least one provider under "providers"`)
	}
	if len(doc.Agents) == 0 {
		return nil, refuse(`configuration must define at least one agent under "agents"`)
	}
	special, err := parseSpecialAgents(doc.SpecialAgents, doc.Agents)
	if err != nil {
		return nil, err
	}
	instructions, err := parseInstructions(doc.Instructions, doc.Agents)
	if err != nil {
		return nil, err
	}
	catalogPath, err := parseCapabilities(doc.Capabilities)
	if err != nil {
		return nil, err
	}
	mcp, err := parseMCP(doc.MCP, doc.Agents)
	if err != nil {
		return nil, err
	}
	leases, err := parseLeases(doc.Agents)
	if err != nil {
		return nil, err
	}
	schemas, err := parseAgentSchemas(doc.Agents)
	if err != nil {
		return nil, err
	}
	return &Config{
		raw:             append([]byte(nil), raw...),
		agents:          sortedKeys(doc.Agents),
		special:         special,
		instructionDirs: instructions,
		catalogPath:     catalogPath,
		mcp:             mcp,
		leases:          leases,
		schemaRefs:      schemas,
	}, nil
}

// Load reads, validates and resolves the configuration document at path. Every
// referenced packet is loaded and checked, and the catalog must match them.
func Load(path string) (*Config, error) {
	if strings.TrimSpace(path) == "" {
		return nil, refuse("configuration path is required")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, refuse("cannot read configuration %q: %v", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, refuse("configuration %q is not a regular file", path)
	}
	if info.Size() > MaxDocumentBytes {
		return nil, refuse("configuration %q exceeds %d bytes", path, MaxDocumentBytes)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, refuse("cannot read configuration %q: %v", path, err)
	}
	cfg, err := Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, refuse("configuration %q: %v", path, err)
	}
	cfg.path = path
	if err := cfg.resolve(filepath.Dir(absolute)); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// resolve loads every artifact the document references. References are relative
// to the configuration file, which is the only place a path is written down.
func (c *Config) resolve(base string) error {
	c.packets = make(map[string]*packet.Packet, len(c.agents))
	roles := make(map[string]string, len(c.agents))
	contracts := make(map[string]map[string]string, len(c.agents))
	for _, agent := range c.agents {
		dir := resolvePath(base, c.instructionDirs[agent])
		p, err := packet.Load(dir)
		if err != nil {
			return fmt.Errorf("%w: instructions.%s: %w", ErrConfig, agent, err)
		}
		if p.Role() != agent {
			return refuse("instructions.%s declares packet role %q; an agent may launch only its own role definition",
				agent, p.Role())
		}
		digest, ok := p.RoleDigest()
		if !ok {
			return refuse("instructions.%s: packet does not declare %s", agent, packet.RoleFile)
		}
		c.packets[agent] = p
		roles[agent] = digest

		// The role contract travels with the packet. All three files or none:
		// preconditions without postconditions would let a step begin with no
		// defined end.
		contract := make(map[string]string, len(packet.ContractFiles))
		var missing []string
		for _, file := range packet.ContractFiles {
			if declared, ok := p.Digest(file); ok {
				contract[file] = declared
			} else {
				missing = append(missing, file)
			}
		}
		if len(missing) > 0 && len(missing) < len(packet.ContractFiles) {
			return refuse("instructions.%s: the role contract is all of %s or none; missing %s",
				agent, strings.Join(packet.ContractFiles, ", "), strings.Join(missing, ", "))
		}
		if len(missing) == 0 {
			contracts[agent] = contract
		}
	}
	c.agentSchemas = make(map[string]AgentSchema, len(c.schemaRefs))
	for _, agent := range sortedKeys(c.schemaRefs) {
		ref := c.schemaRefs[agent]
		var resolved AgentSchema
		if ref.Entry != "" {
			parsed, path, err := loadAgentSchema(base, agent, "entrySchema", ref.Entry)
			if err != nil {
				return err
			}
			resolved.Entry, resolved.EntryPath = parsed, path
		}
		if ref.Exit != "" {
			parsed, path, err := loadAgentSchema(base, agent, "exitSchema", ref.Exit)
			if err != nil {
				return err
			}
			resolved.Exit, resolved.ExitPath = parsed, path
		}
		c.agentSchemas[agent] = resolved
	}
	cat, err := catalog.Load(resolvePath(base, c.catalogPath))
	if err != nil {
		return fmt.Errorf("%w: capabilities: %w", ErrConfig, err)
	}
	if err := cat.Verify(roles); err != nil {
		return fmt.Errorf("%w: capabilities: %w", ErrConfig, err)
	}
	if err := cat.VerifyContract(contracts); err != nil {
		return fmt.Errorf("%w: capabilities: %w", ErrConfig, err)
	}
	c.catalog = cat
	c.catalogFile = resolvePath(base, c.catalogPath)
	return nil
}

func resolvePath(base, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(base, path)
}

// loadAgentSchema reads and parses one declared step contract. A missing,
// unreadable or unenforceable schema is a refusal: the document pointed at it,
// so a silent no-op would leave the contract declared and unchecked.
func loadAgentSchema(base, agent, node, path string) (*schema.Schema, string, error) {
	resolved := resolvePath(base, path)
	raw, err := os.ReadFile(resolved)
	if err != nil {
		return nil, "", refuse("agents.%s.%s %q: %v", agent, node, path, err)
	}
	parsed, err := schema.Parse(resolved, raw)
	if err != nil {
		return nil, "", refuse("agents.%s.%s: %v", agent, node, err)
	}
	return parsed, resolved, nil
}

func parseSpecialAgents(raw map[string]json.RawMessage, agents map[string]json.RawMessage) (map[string]SpecialAgent, error) {
	if raw == nil {
		return nil, refuse(`configuration must define "special-agents" with a "%s" entry`, RoutePlanner)
	}
	if len(raw) == 0 {
		return nil, refuse(`"special-agents" must name at least one special agent; "%s" is required`, RoutePlanner)
	}
	parsed := map[string]SpecialAgent{}
	for _, name := range sortedKeys(raw) {
		if !knownSpecialAgents[name] {
			return nil, refuse("unknown special agent %q under \"special-agents\"; known: %s", name, strings.Join(sortedKeys(knownSpecialAgents), ", "))
		}
		if len(raw[name]) == 0 || bytes.Equal(bytes.TrimSpace(raw[name]), []byte("null")) {
			return nil, refuse(`special agent %q must be an object naming an "agent"`, name)
		}
		var special SpecialAgent
		if err := strictDecode(raw[name], &special); err != nil {
			return nil, refuse("special agent %q is not a valid document: %v", name, err)
		}
		if strings.TrimSpace(special.Agent) == "" {
			return nil, refuse(`special agent %q must name an agent in "agent"`, name)
		}
		if _, ok := agents[special.Agent]; !ok {
			return nil, refuse(`special agent %q names agent %q, which "agents" does not define; defined agents: %s`,
				name, special.Agent, strings.Join(sortedKeys(agents), ", "))
		}
		parsed[name] = special
	}
	if _, ok := parsed[RoutePlanner]; !ok {
		return nil, refuse(`"special-agents" must define "%s"`, RoutePlanner)
	}
	return parsed, nil
}

// parseInstructions enforces one role definition per agent: every listed agent
// must have a packet, and no packet may be filed under an undefined agent.
func parseInstructions(raw map[string]json.RawMessage, agents map[string]json.RawMessage) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, refuse(`"instructions" must give every agent its own packet under "instructions"`)
	}
	dirs := make(map[string]string, len(raw))
	for _, agent := range sortedKeys(raw) {
		if _, ok := agents[agent]; !ok {
			return nil, refuse(`"instructions" names agent %q, which "agents" does not define; defined agents: %s`,
				agent, strings.Join(sortedKeys(agents), ", "))
		}
		var ref InstructionRef
		if err := strictDecode(raw[agent], &ref); err != nil {
			return nil, refuse("instructions.%s is not a valid document: %v", agent, err)
		}
		if strings.TrimSpace(ref.Packet) == "" {
			return nil, refuse(`instructions.%s must name its packet directory in "packet"`, agent)
		}
		dirs[agent] = ref.Packet
	}
	for _, agent := range sortedKeys(agents) {
		if _, ok := dirs[agent]; !ok {
			return nil, refuse(`agent %q has no instruction packet; every agent needs exactly one role definition`, agent)
		}
	}
	return dirs, nil
}

// MCPServer is one MCP server a configuration may launch: where the tool lives
// in the worktree a route manages, how it is built at the checked-out head, and
// the fixed arguments it is started with. The route names servers; it never
// names a command.
type MCPServer struct {
	Path  string   `json:"path"`
	Build []string `json:"build,omitempty"`
	Args  []string `json:"args,omitempty"`
	Ready string   `json:"ready,omitempty"`
}

// MCPPermission is one MCP server an agent may declare on a step, together
// with the tools the agent may call on it. AllowedTools is either exactly
// ["*"] or a non-empty list of unique exact tool names.
type MCPPermission struct {
	Server       string   `json:"server"`
	AllowedTools []string `json:"allowedTools"`
}

// MCP is the configuration's known servers and the subset each agent may
// declare on a step. The three levels are nested by construction: a step's
// declaration must sit inside its agent's subset, which must sit inside this
// known set. A name absent here cannot be launched at all. Permissions keeps
// the full per-role allowlist, while Permitted is the server-name subset
// derived from it for route validation.
type MCP struct {
	Servers     map[string]MCPServer
	Permitted   map[string][]string
	Permissions map[string][]MCPPermission
}

// MCPServers is the known server set, keyed by name.
func (c *Config) MCPServers() map[string]MCPServer { return c.mcp.Servers }

// MCPPermitted is each agent's permitted server subset, derived from its mcp
// entries for route validation.
func (c *Config) MCPPermitted() map[string][]string { return c.mcp.Permitted }

// MCPPermissions is each agent's declared MCP permissions in document order.
func (c *Config) MCPPermissions() map[string][]MCPPermission {
	permissions := make(map[string][]MCPPermission, len(c.mcp.Permissions))
	for agent, entries := range c.mcp.Permissions {
		permissions[agent] = cloneMCPPermissions(entries)
	}
	return permissions
}

// MCPPermissionsFor is one agent's declared MCP permissions, or nil.
func (c *Config) MCPPermissionsFor(agent string) []MCPPermission {
	entries, ok := c.mcp.Permissions[agent]
	if !ok {
		return nil
	}
	return cloneMCPPermissions(entries)
}

func cloneMCPPermissions(entries []MCPPermission) []MCPPermission {
	cloned := make([]MCPPermission, len(entries))
	for index, entry := range entries {
		cloned[index] = MCPPermission{
			Server:       entry.Server,
			AllowedTools: append([]string(nil), entry.AllowedTools...),
		}
	}
	return cloned
}

// LeasePermitted is each agent's permitted lease keys. A plan chooses WHEN a key
// is held; the configuration limits WHAT an agent may require. A missing agent
// means "may require none".
func (c *Config) LeasePermitted() map[string][]string { return c.leases }

// MCPPermittedFor is one agent's permitted subset, or nil.
func (c *Config) MCPPermittedFor(agent string) []string { return c.mcp.Permitted[agent] }

// parseMCP reads the known servers and each agent's permitted subset. A
// declaration may only name a permitted server, so the subset has to be valid
// before any route is accepted. Each per-agent entry is an object naming one
// server and its allowed tools; the legacy string form is refused.
func parseMCP(raw json.RawMessage, agents map[string]json.RawMessage) (MCP, error) {
	mcp := MCP{
		Servers:     map[string]MCPServer{},
		Permitted:   map[string][]string{},
		Permissions: map[string][]MCPPermission{},
	}
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return mcp, nil
	}
	var block struct {
		Servers map[string]MCPServer `json:"servers"`
	}
	if err := strictDecode(raw, &block); err != nil {
		return mcp, refuse("mcp is not a valid document: %v", err)
	}
	for name, server := range block.Servers {
		if !mcpServerName.MatchString(name) {
			return mcp, refuse("mcp server %q must match %s", name, mcpServerName)
		}
		if strings.TrimSpace(server.Path) == "" || filepath.IsAbs(server.Path) || filepath.Clean(server.Path) != server.Path {
			return mcp, refuse("mcp server %q must name a clean relative path in the worktree", name)
		}
		if len(server.Build) == 0 {
			return mcp, refuse("mcp server %q declares no build command", name)
		}
	}
	mcp.Servers = block.Servers

	for _, agent := range sortedKeys(agents) {
		body := agents[agent]
		if len(bytes.TrimSpace(body)) == 0 {
			continue
		}
		var entry struct {
			MCP json.RawMessage `json:"mcp,omitempty"`
		}
		if err := json.Unmarshal(body, &entry); err != nil {
			return mcp, refuse("agents.%s is not a valid document: %v", agent, err)
		}
		if len(bytes.TrimSpace(entry.MCP)) == 0 || bytes.Equal(bytes.TrimSpace(entry.MCP), []byte("null")) {
			continue
		}
		var rawEntries []json.RawMessage
		if err := json.Unmarshal(entry.MCP, &rawEntries); err != nil {
			return mcp, refuse("agents.%s.mcp must be an array of objects with \"server\" and \"allowedTools\"", agent)
		}
		seen := map[string]bool{}
		permitted := make([]string, 0, len(rawEntries))
		permissions := make([]MCPPermission, 0, len(rawEntries))
		for _, rawEntry := range rawEntries {
			permission, err := parseMCPPermission(agent, rawEntry, block.Servers)
			if err != nil {
				return mcp, err
			}
			if seen[permission.Server] {
				return mcp, refuse("agents.%s repeats mcp server %q", agent, permission.Server)
			}
			seen[permission.Server] = true
			permitted = append(permitted, permission.Server)
			permissions = append(permissions, permission)
		}
		if len(permitted) > 0 {
			mcp.Permitted[agent] = permitted
			mcp.Permissions[agent] = permissions
		}
	}
	return mcp, nil
}

// parseMCPPermission reads one per-role mcp entry. It has exactly the keys
// "server" and "allowedTools": a legacy string entry is refused rather than
// converted, so a cutover cannot leave a half-understood allowlist behind.
func parseMCPPermission(agent string, raw json.RawMessage, servers map[string]MCPServer) (MCPPermission, error) {
	var permission MCPPermission
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		if len(trimmed) > 0 && trimmed[0] == '"' {
			return permission, refuse("agents.%s.mcp entry is a string; entries must be objects with \"server\" and \"allowedTools\"", agent)
		}
		return permission, refuse("agents.%s.mcp entry must be an object with \"server\" and \"allowedTools\"", agent)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return permission, refuse("agents.%s.mcp entry is not a valid object: %v", agent, err)
	}
	for key := range fields {
		if key != "server" && key != "allowedTools" {
			return permission, refuse("agents.%s.mcp entry declares unknown key %q; an entry has exactly \"server\" and \"allowedTools\"", agent, key)
		}
	}
	serverRaw, hasServer := fields["server"]
	toolsRaw, hasTools := fields["allowedTools"]
	if !hasServer || !hasTools {
		return permission, refuse("agents.%s.mcp entry must declare both \"server\" and \"allowedTools\"", agent)
	}
	if bytes.Equal(bytes.TrimSpace(serverRaw), []byte("null")) {
		return permission, refuse("agents.%s.mcp entry server must be a non-empty server name", agent)
	}
	var server string
	if err := json.Unmarshal(serverRaw, &server); err != nil || strings.TrimSpace(server) == "" {
		return permission, refuse("agents.%s.mcp entry server must be a non-empty server name", agent)
	}
	if _, ok := servers[server]; !ok {
		return permission, refuse("agents.%s permits mcp server %q, which mcp.servers does not define", agent, server)
	}
	tools, err := parseAllowedTools(agent, server, toolsRaw)
	if err != nil {
		return permission, err
	}
	permission.Server = server
	permission.AllowedTools = tools
	return permission, nil
}

// parseAllowedTools validates one server's tool allowlist. The wildcard is
// all or nothing: exactly ["*"] permits every tool, while any other list names
// one or more unique, non-empty exact tool names.
func parseAllowedTools(agent, server string, raw json.RawMessage) ([]string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] != '[' {
		return nil, refuse("agents.%s.mcp server %q allowedTools must be either [\"*\"] or a non-empty array of unique tool names", agent, server)
	}
	var tools []string
	if err := json.Unmarshal(trimmed, &tools); err != nil {
		return nil, refuse("agents.%s.mcp server %q allowedTools must be an array of tool names: %v", agent, server, err)
	}
	if len(tools) == 0 {
		return nil, refuse("agents.%s.mcp server %q allowedTools must not be empty; use [\"*\"] or name tools", agent, server)
	}
	hasWildcard := false
	hasName := false
	for _, tool := range tools {
		if tool == "*" {
			hasWildcard = true
			continue
		}
		hasName = true
	}
	if hasWildcard {
		if hasName {
			return nil, refuse("agents.%s.mcp server %q allowedTools mixes the wildcard \"*\" with named tools; use exactly [\"*\"] or a list of tool names", agent, server)
		}
		if len(tools) > 1 {
			return nil, refuse("agents.%s.mcp server %q allowedTools repeats the wildcard \"*\"; use exactly [\"*\"]", agent, server)
		}
		return []string{"*"}, nil
	}
	seen := map[string]bool{}
	for _, tool := range tools {
		if strings.TrimSpace(tool) == "" {
			return nil, refuse("agents.%s.mcp server %q allowedTools declares an empty tool name", agent, server)
		}
		if tool != strings.TrimSpace(tool) {
			return nil, refuse("agents.%s.mcp server %q allowedTools tool name %q has surrounding whitespace; tool names are exact", agent, server, tool)
		}
		if seen[tool] {
			return nil, refuse("agents.%s.mcp server %q repeats allowedTools entry %q", agent, server, tool)
		}
		seen[tool] = true
	}
	return append([]string(nil), tools...), nil
}

// parseLeases reads each agent's permitted lease keys. A key is a free-form
// resource name (build:global, merge:development, resource:<scope>/<name>/<variant>);
// what matters here is that every requirement a plan can express is declared by
// the agent that will require it, so an undeclared requirement cannot appear at
// runtime.
// allowedAgentKeys is the closed set of keys one agent entry may carry. Any
// other key is refused rather than dropped: a configuration that carries a node
// the runtime does not read is a contract that looks landed and is inert, which
// is the failure this check exists to prevent.
var allowedAgentKeys = map[string]bool{
	"selection":   true,
	"choices":     true,
	"description": true,
	"mcp":         true,
	"leases":      true,
	"entrySchema": true,
	"exitSchema":  true,
}

// parseAgentSchemas reads each agent's optional step contract pointers, and
// refuses an agent entry that carries a key outside the closed set.
func parseAgentSchemas(agents map[string]json.RawMessage) (map[string]agentSchemaRef, error) {
	refs := map[string]agentSchemaRef{}
	for _, agent := range sortedKeys(agents) {
		body := agents[agent]
		if len(bytes.TrimSpace(body)) == 0 {
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			return nil, refuse("agents.%s is not a valid document: %v", agent, err)
		}
		for key := range fields {
			if !allowedAgentKeys[key] {
				return nil, refuse("agents.%s declares unknown key %q; an agent entry may carry only %s",
					agent, key, strings.Join(sortedKeys(allowedAgentKeys), ", "))
			}
		}
		var ref agentSchemaRef
		for key, target := range map[string]*string{"entrySchema": &ref.Entry, "exitSchema": &ref.Exit} {
			raw, ok := fields[key]
			if !ok {
				continue
			}
			var path string
			if err := json.Unmarshal(raw, &path); err != nil {
				return nil, refuse("agents.%s.%s must be a path string: %v", agent, key, err)
			}
			if strings.TrimSpace(path) == "" {
				return nil, refuse("agents.%s.%s must name a file; an empty path declares nothing", agent, key)
			}
			*target = path
		}
		if ref.Entry != "" || ref.Exit != "" {
			refs[agent] = ref
		}
	}
	return refs, nil
}

// AgentSchemas reports one agent's declared entry and exit contracts. An agent
// that declares neither reports a zero value whose Declared is false.
func (c *Config) AgentSchemas(agent string) AgentSchema { return c.agentSchemas[agent] }

func parseLeases(agents map[string]json.RawMessage) (map[string][]string, error) {
	permitted := map[string][]string{}
	for agent, body := range agents {
		if len(bytes.TrimSpace(body)) == 0 {
			continue
		}
		var entry struct {
			Leases []string `json:"leases,omitempty"`
		}
		if err := json.Unmarshal(body, &entry); err != nil {
			return nil, refuse("agents.%s is not a valid document: %v", agent, err)
		}
		seen := map[string]bool{}
		keys := make([]string, 0, len(entry.Leases))
		for _, key := range entry.Leases {
			if strings.TrimSpace(key) == "" {
				return nil, refuse("agents.%s declares an empty lease key", agent)
			}
			if seen[key] {
				return nil, refuse("agents.%s repeats lease key %q", agent, key)
			}
			seen[key] = true
			keys = append(keys, key)
		}
		if len(keys) > 0 {
			permitted[agent] = keys
		}
	}
	return permitted, nil
}

func parseCapabilities(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return "", refuse(`configuration must name the catalog its special agents read under "capabilities"`)
	}
	var ref CapabilitiesRef
	if err := strictDecode(raw, &ref); err != nil {
		return "", refuse("capabilities is not a valid document: %v", err)
	}
	if strings.TrimSpace(ref.Catalog) == "" {
		return "", refuse(`capabilities must name the catalog path in "catalog"`)
	}
	return ref.Catalog, nil
}

func strictDecode(raw []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	return expectEndOfDocument(decoder)
}

func expectEndOfDocument(decoder *json.Decoder) error {
	var trailing json.RawMessage
	err := decoder.Decode(&trailing)
	switch {
	case err == nil:
		return refuse("configuration contains more than one JSON document")
	case errors.Is(err, io.EOF):
		return nil
	default:
		return refuse("configuration has unreadable trailing content: %v", err)
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Path is the file the configuration was loaded from, empty after Parse.
func (c *Config) Path() string { return c.path }

// Raw is the exact accepted document. Callers that hand the configuration to
// another program must pass these bytes, not a fresh read of Path.
func (c *Config) Raw() []byte { return append([]byte(nil), c.raw...) }

// Agents lists the defined agent names in sorted order.
func (c *Config) Agents() []string { return append([]string(nil), c.agents...) }

// SpecialAgent reports the named special agent and whether it is defined.
func (c *Config) SpecialAgent(name string) (SpecialAgent, bool) {
	special, ok := c.special[name]
	return special, ok
}

// RoutePlannerAgent is the agent that plans a route through the state machine.
// Load and Parse guarantee it exists.
func (c *Config) RoutePlannerAgent() string { return c.special[RoutePlanner].Agent }

// TransitionValidatorAgent names the agent that judges a state transition, or ""
// when the configuration declares none and the deterministic hook governs.
func (c *Config) TransitionValidatorAgent() string {
	if special, ok := c.special[TransitionValidator]; ok {
		return special.Agent
	}
	return c.special[LegacySupervisor].Agent
}

// ArbiterAgent names the agent that answers a step's question independently, or
// "" when the configuration declares no arbiter and questions go to the owner.
func (c *Config) ArbiterAgent() string { return c.special[Arbiter].Agent }

// Packet is one agent's single role definition, available after Load.
func (c *Config) Packet(agent string) (*packet.Packet, bool) {
	p, ok := c.packets[agent]
	return p, ok
}

// Catalog is the capability view the special agents read, available after Load.
func (c *Config) Catalog() *catalog.Catalog { return c.catalog }

// CatalogPath is the resolved catalog path, available after Load.
func (c *Config) CatalogPath() string { return c.catalogFile }

// InstructionDir is the resolved packet directory for one agent, available
// after Load.
func (c *Config) InstructionDir(agent string) string {
	if p, ok := c.packets[agent]; ok {
		return p.Dir()
	}
	return ""
}
