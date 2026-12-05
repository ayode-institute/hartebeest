// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package catalog builds and reads the capability catalog a special agent needs
// in order to plan across every role.
//
// A packet gives one agent one role definition. A catalog gives the route-planner
// all of them: each agent's role text, its skills, and the operations it owns or
// may call. It is derived from a role tree, never authored by hand, and it
// carries no paths: the configuration remains the single source of where each
// packet lives, and the catalog's role digests prove the capability view is the
// same view the packets were built from.
package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ErrCatalog classifies every catalog Hartebeest refuses.
var ErrCatalog = errors.New("capability catalog refused")

// Version is the only catalog document version Hartebeest reads.
const Version = 1

// RoleFile is the per-agent role definition every catalog entry summarises.
const RoleFile = "role.md"

// The role contract: when the agent may begin, when its work is complete, and
// what it may tolerate while working. Every role declares all three.
const (
	PreconditionsFile  = "preconditions.md"
	PostconditionsFile = "postconditions.md"
	InvariantsFile     = "invariants.md"
)

// ContractFiles is the contract triple in reading order.
var ContractFiles = []string{PreconditionsFile, PostconditionsFile, InvariantsFile}

// MissionPrefix marks the one-line mission contract inside role.md.
const MissionPrefix = "**Mission:**"

// SkillsDir is where a role's skills live.
const SkillsDir = "skills"

const (
	maxCatalogBytes = 8 << 20
	maxRoleBytes    = 1 << 20
	maxToolingBytes = 4 << 20
)

// Catalog is the whole-fleet capability view.
type Catalog struct {
	Version int     `json:"version"`
	Agents  []Entry `json:"agents"`
}

// Entry is one agent's capabilities and its contract.
type Entry struct {
	Agent string `json:"agent"`
	// Mission is the one line the agent exists to do. It is extracted from
	// role.md, never authored twice.
	Mission        string   `json:"mission"`
	Role           Doc      `json:"role"`
	Preconditions  Doc      `json:"preconditions"`
	Postconditions Doc      `json:"postconditions"`
	Invariants     Doc      `json:"invariants"`
	Skills         []string `json:"skills"`
	Operations     []string `json:"operations,omitempty"`
	Callable       []string `json:"callable,omitempty"`
}

// Doc is one role document and the digest that binds it.
type Doc struct {
	SHA256 string `json:"sha256"`
	Text   string `json:"text"`
}

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrCatalog, fmt.Sprintf(format, args...))
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// tooling is the operation catalog a role tree may carry. Only the three fields
// the catalog summarises are read.
type tooling struct {
	SchemaVersion int `json:"schemaVersion"`
	Entries       []struct {
		Operation          string   `json:"operation"`
		TargetRole         string   `json:"targetRole"`
		AllowedCallerRoles []string `json:"allowedCallerRoles"`
	} `json:"entries"`
}

// Build derives the catalog from a role tree: every immediate subdirectory that
// holds a role.md is one agent. Rebuilding after a role change is the only way
// to keep the planner's view current.
func Build(agentsDir string) (*Catalog, error) {
	root, err := filepath.Abs(agentsDir)
	if err != nil {
		return nil, refuse("agents directory %q: %v", agentsDir, err)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil, refuse("agents directory %q is not a readable directory", agentsDir)
	}
	ops, err := readTooling(root)
	if err != nil {
		return nil, err
	}
	entries, err := readRoles(root)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, refuse("agents directory %q holds no role directories", agentsDir)
	}
	for i := range entries {
		name := entries[i].Agent
		entries[i].Operations = operationsFor(ops, name)
		entries[i].Callable = callableBy(ops, name)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Agent < entries[j].Agent })
	return &Catalog{Version: Version, Agents: entries}, nil
}

func readRoles(root string) ([]Entry, error) {
	dirs, err := os.ReadDir(root)
	if err != nil {
		return nil, refuse("agents directory %q: %v", root, err)
	}
	var entries []Entry
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		name := dir.Name()
		rolePath := filepath.Join(root, name, RoleFile)
		text, err := os.ReadFile(rolePath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, refuse("role %q: %v", name, err)
		}
		if len(text) == 0 {
			return nil, refuse("role %q: %s is empty", name, RoleFile)
		}
		if len(text) > maxRoleBytes {
			return nil, refuse("role %q: %s exceeds %d bytes", name, RoleFile, maxRoleBytes)
		}
		mission, err := missionOf(name, text)
		if err != nil {
			return nil, err
		}
		entry := Entry{
			Agent:   name,
			Mission: mission,
			Role:    Doc{SHA256: digest(text), Text: string(text)},
			Skills:  readSkills(filepath.Join(root, name, SkillsDir)),
		}
		for _, file := range ContractFiles {
			data, err := os.ReadFile(filepath.Join(root, name, file))
			if errors.Is(err, os.ErrNotExist) {
				return nil, refuse("role %q: %s is missing; every role declares preconditions, postconditions and invariants", name, file)
			}
			if err != nil {
				return nil, refuse("role %q: %s: %v", name, file, err)
			}
			if len(data) == 0 || len(data) > maxRoleBytes {
				return nil, refuse("role %q: %s must be a non-empty document under %d bytes", name, file, maxRoleBytes)
			}
			doc := Doc{SHA256: digest(data), Text: string(data)}
			switch file {
			case PreconditionsFile:
				entry.Preconditions = doc
			case PostconditionsFile:
				entry.Postconditions = doc
			case InvariantsFile:
				entry.Invariants = doc
			}
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// missionOf extracts the single mission line from a role document. The mission is
// written once, in role.md, and derived into the catalog; a second authored copy
// could disagree.
func missionOf(role string, text []byte) (string, error) {
	var found []string
	for _, line := range strings.Split(string(text), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, MissionPrefix) {
			found = append(found, strings.TrimSpace(strings.TrimPrefix(trimmed, MissionPrefix)))
		}
	}
	switch {
	case len(found) == 0:
		return "", refuse("role %q: %s must declare its mission on one line beginning %q", role, RoleFile, MissionPrefix)
	case len(found) > 1:
		return "", refuse("role %q: %s declares %d mission lines; exactly one is allowed", role, RoleFile, len(found))
	case found[0] == "":
		return "", refuse("role %q: %s mission line is empty", role, RoleFile)
	}
	return found[0], nil
}

func readSkills(dir string) []string {
	dirs, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	skills := make([]string, 0, len(dirs))
	for _, entry := range dirs {
		if entry.IsDir() {
			skills = append(skills, entry.Name())
		}
	}
	sort.Strings(skills)
	return skills
}

func readTooling(root string) (*tooling, error) {
	path := filepath.Join(root, "tooling.json")
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, refuse("tooling: %v", err)
	}
	if info.Size() > maxToolingBytes {
		return nil, refuse("tooling exceeds %d bytes", maxToolingBytes)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, refuse("tooling: %v", err)
	}
	var doc tooling
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&doc); err != nil {
		return nil, refuse("tooling: %v", err)
	}
	if doc.SchemaVersion != 1 {
		return nil, refuse("tooling schemaVersion must be 1")
	}
	return &doc, nil
}

func operationsFor(doc *tooling, agent string) []string {
	if doc == nil {
		return nil
	}
	set := map[string]bool{}
	for _, entry := range doc.Entries {
		if entry.TargetRole == agent && entry.Operation != "" {
			set[entry.Operation] = true
		}
	}
	return sorted(set)
}

func callableBy(doc *tooling, agent string) []string {
	if doc == nil {
		return nil
	}
	set := map[string]bool{}
	for _, entry := range doc.Entries {
		if entry.Operation == "" {
			continue
		}
		for _, role := range entry.AllowedCallerRoles {
			if role == agent {
				set[entry.Operation] = true
				break
			}
		}
	}
	return sorted(set)
}

func sorted(set map[string]bool) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for value := range set {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

// Load reads and validates the catalog at path.
func Load(path string) (*Catalog, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, refuse("cannot read catalog %q: %v", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, refuse("catalog %q is not a regular file", path)
	}
	if info.Size() > maxCatalogBytes {
		return nil, refuse("catalog %q exceeds %d bytes", path, maxCatalogBytes)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, refuse("cannot read catalog %q: %v", path, err)
	}
	var doc Catalog
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&doc); err != nil {
		return nil, refuse("catalog %q is not a valid document: %v", path, err)
	}
	if err := expectEnd(decoder); err != nil {
		return nil, refuse("catalog %q: %v", path, err)
	}
	if doc.Version != Version {
		return nil, refuse("catalog %q: version must be %d", path, Version)
	}
	if len(doc.Agents) == 0 {
		return nil, refuse("catalog %q: must cover at least one agent", path)
	}
	seen := map[string]bool{}
	for _, entry := range doc.Agents {
		name := strings.TrimSpace(entry.Agent)
		if name == "" {
			return nil, refuse("catalog %q: every entry must name an agent", path)
		}
		if seen[name] {
			return nil, refuse("catalog %q: agent %q appears twice", path, name)
		}
		seen[name] = true
		if strings.TrimSpace(entry.Mission) == "" {
			return nil, refuse("catalog %q: agent %q must carry its mission line", path, name)
		}
		for label, doc := range map[string]Doc{
			RoleFile:           entry.Role,
			PreconditionsFile:  entry.Preconditions,
			PostconditionsFile: entry.Postconditions,
			InvariantsFile:     entry.Invariants,
		} {
			if doc.SHA256 == "" || doc.Text == "" {
				return nil, refuse("catalog %q: agent %q must carry %s and its digest", path, name, label)
			}
			if !strings.EqualFold(doc.SHA256, digest([]byte(doc.Text))) {
				return nil, refuse("catalog %q: agent %q %s text does not match its digest", path, name, label)
			}
		}
	}
	return &doc, nil
}

// Verify binds the catalog to the configuration: both must cover exactly the same
// agents, and each agent's catalog role digest must equal the role.md digest the
// agent's own packet declares. A route planned from a stale catalog is a route
// planned from a different fleet.
func (c *Catalog) Verify(roles map[string]string) error {
	if len(roles) == 0 {
		return refuse("no agent role digests to verify")
	}
	declared := make(map[string]string, len(c.Agents))
	for _, entry := range c.Agents {
		declared[entry.Agent] = entry.Role.SHA256
	}
	names := make([]string, 0, len(roles))
	for name := range roles {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		digest, ok := declared[name]
		if !ok {
			return refuse("catalog does not cover agent %q, which the configuration defines", name)
		}
		if !strings.EqualFold(digest, roles[name]) {
			return refuse("catalog agent %q was built from a different %s than its packet; rebuild the catalog",
				name, RoleFile)
		}
	}
	for _, entry := range c.Agents {
		if _, ok := roles[entry.Agent]; !ok {
			return refuse("catalog covers agent %q, which the configuration does not define", entry.Agent)
		}
	}
	return nil
}

// VerifyContract binds the catalog's contract documents to the ones the packets
// carry: a planner deciding whether an agent may even begin a step must be reading
// the same preconditions the launch will enforce.
func (c *Catalog) VerifyContract(contracts map[string]map[string]string) error {
	for agent, docs := range contracts {
		entry, ok := c.Entry(agent)
		if !ok {
			return refuse("catalog does not cover agent %q", agent)
		}
		for _, file := range ContractFiles {
			declared, ok := docs[file]
			if !ok {
				return refuse("agent %q: the packet declares a contract without %s", agent, file)
			}
			carried := ""
			switch file {
			case PreconditionsFile:
				carried = entry.Preconditions.SHA256
			case PostconditionsFile:
				carried = entry.Postconditions.SHA256
			case InvariantsFile:
				carried = entry.Invariants.SHA256
			}
			if !strings.EqualFold(carried, declared) {
				return refuse("catalog agent %q was built from a different %s than its packet; rebuild the catalog", agent, file)
			}
		}
	}
	return nil
}

// Entry reports one agent's capabilities.
func (c *Catalog) Entry(name string) (Entry, bool) {
	for _, entry := range c.Agents {
		if entry.Agent == name {
			return entry, true
		}
	}
	return Entry{}, false
}

// Encode renders the catalog as the committed document, one agent per line group
// and a trailing newline. HTML escaping is off: role text is Markdown, and
// escaped angle brackets make the file unreadable to the reviewer who has to
// diff it.
func (c *Catalog) Encode() ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(c); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func expectEnd(decoder *json.Decoder) error {
	var trailing json.RawMessage
	err := decoder.Decode(&trailing)
	switch {
	case err == nil:
		return errors.New("document contains more than one JSON object")
	case errors.Is(err, io.EOF):
		return nil
	default:
		return fmt.Errorf("unreadable trailing content: %v", err)
	}
}
