// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// hc compiles a repository's .agents/ workflow into the configuration
// Hartebeest consumes.
//
// The accepted source layout is intentionally small and repository-owned:
//
//	.agents/agents.json     providers and agents (a Klipspringer agents.json)
//	.agents/machine.json    the state machine the repository walks
//	.agents/roles/<agent>/  role.md, preconditions.md, postconditions.md,
//	                        invariants.md, plus any role-local supporting files
//	.agents/repository.md   this repository's layout, commands and prerequisites
//	.agents/workflow.md     the normative description of the five steps
//
// validate checks the source files. compile produces the Hartebeest-owned
// nodes (special-agents, instructions, capabilities), a packet manifest per
// role, the derived catalog, and the Blesbok projection. The source tree is
// never modified.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/ayode-institute/hartebeest/internal/catalog"
	"github.com/ayode-institute/hartebeest/internal/config"
	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/packet"
)

const (
	agentsDirectory = ".agents"
	agentsFile      = "agents.json"
	machineFile     = "machine.json"
	rolesDirectory  = "roles"
	repositoryFile  = "repository.md"
	workflowFile    = "workflow.md"

	compiledAgents     = "agents.json"
	compiledMachine    = "machine.json"
	compiledCatalog    = "catalog.json"
	compiledProjection = "projection.json"
	compiledPackets    = "packets"
	compiledContext    = "context"

	routePlannerAgent  = "route-planner"
	succeededTerminal  = "succeeded"
	needsHumanTerminal = "needs-human"
)

// roleFiles are the four files every repository role must declare, in the
// order a reader expects them.
var roleFiles = []string{
	"role.md",
	"preconditions.md",
	"postconditions.md",
	"invariants.md",
}

// agentName keeps agent names usable as directory names, packet roles and
// machine state members.
var agentName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

// terminalNames are the only names a repository machine may use for a
// terminal state. A successful walk ends at succeeded; an outcome that needs
// an operator ends at needs-human. "merged" is a step, never a terminal.
var terminalNames = map[string]bool{
	succeededTerminal:  true,
	needsHumanTerminal: true,
}

// source is the validated repository workflow hc reads.
type source struct {
	root       string
	providers  map[string]json.RawMessage
	agents     map[string]json.RawMessage
	mcp        json.RawMessage
	machine    *machine.Machine
	machineRaw []byte
	roles      map[string]map[string][]byte
	context    map[string][]byte
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

const usage = `hc — compile a repository's .agents/ workflow for Hartebeest.

usage:
  hc validate [--root DIR]              validate the repository's .agents/ files
  hc compile  [--root DIR] [--output DIR] [--force]
                                        validate and write the compiled files
  hc help                               print this text

The source is <root>/.agents/ by default. compile writes <root>/.build/hc/
by default, or the directory named by --output. The source tree is never
modified. --force replaces a non-empty output directory.
`

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	case "validate":
		return validateCommand(args[1:], stdout, stderr)
	case "compile":
		return compileCommand(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "hc: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

func validateCommand(args []string, stdout, stderr io.Writer) int {
	set := flag.NewFlagSet("validate", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	root := set.String("root", ".", "repository root holding .agents/")
	if err := set.Parse(args); err != nil {
		return 2
	}
	if set.NArg() > 0 {
		fmt.Fprintf(stderr, "hc: unexpected argument %q\n", set.Arg(0))
		return 2
	}
	absolute, err := filepath.Abs(*root)
	if err != nil {
		fmt.Fprintf(stderr, "hc: %v\n", err)
		return 1
	}
	src, errs := load(absolute)
	if len(errs) == 0 {
		errs = validate(src)
	}
	if len(errs) > 0 {
		report(stderr, errs)
		return 1
	}
	fmt.Fprintf(stdout, "valid %s: %d agents, %d states, terminals %s\n",
		absolute, len(src.agents), len(src.machine.States), strings.Join(src.machine.Terminal, ", "))
	return 0
}

func compileCommand(args []string, stdout, stderr io.Writer) int {
	set := flag.NewFlagSet("compile", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	root := set.String("root", ".", "repository root holding .agents/")
	output := set.String("output", "", "compiled output directory (default <root>/.build/hc)")
	force := set.Bool("force", false, "replace a non-empty output directory")
	if err := set.Parse(args); err != nil {
		return 2
	}
	if set.NArg() > 0 {
		fmt.Fprintf(stderr, "hc: unexpected argument %q\n", set.Arg(0))
		return 2
	}
	absolute, err := filepath.Abs(*root)
	if err != nil {
		fmt.Fprintf(stderr, "hc: %v\n", err)
		return 1
	}
	src, errs := load(absolute)
	if len(errs) == 0 {
		errs = validate(src)
	}
	if len(errs) > 0 {
		report(stderr, errs)
		return 1
	}
	destination := *output
	if destination == "" {
		destination = filepath.Join(absolute, ".build", "hc")
	}
	if !filepath.IsAbs(destination) {
		destination = filepath.Join(absolute, destination)
	}
	if err := compile(src, destination, *force); err != nil {
		fmt.Fprintf(stderr, "hc: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "compiled %s: %d agents, %d states, terminals %s\n",
		destination, len(src.agents), len(src.machine.States), strings.Join(src.machine.Terminal, ", "))
	return 0
}

func report(stderr io.Writer, errs []error) {
	for _, err := range errs {
		fmt.Fprintf(stderr, "hc: %v\n", err)
	}
}

// load reads the repository workflow. It returns every error it can report in
// one pass so an author fixes a set, not one line per run.
func load(root string) (*source, []error) {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil, []error{fmt.Errorf("%s: not a readable directory", root)}
	}
	agentsDir := filepath.Join(root, agentsDirectory)
	src := &source{
		root:    root,
		roles:   map[string]map[string][]byte{},
		context: map[string][]byte{},
	}

	agentsRaw, err := os.ReadFile(filepath.Join(agentsDir, agentsFile))
	if err != nil {
		return nil, []error{fmt.Errorf("%s/%s: %v", agentsDirectory, agentsFile, err)}
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(agentsRaw, &document); err != nil {
		return nil, []error{fmt.Errorf("%s/%s: invalid JSON: %v", agentsDirectory, agentsFile, err)}
	}
	for key := range document {
		switch key {
		case "providers", "agents", "mcp":
		default:
			fail("%s/%s: %q is not a source node; hc owns special-agents, instructions and capabilities",
				agentsDirectory, agentsFile, key)
		}
	}
	if err := decodeObject(document["providers"], &src.providers); err != nil {
		fail("%s/%s: providers: %v", agentsDirectory, agentsFile, err)
	}
	if err := decodeObject(document["agents"], &src.agents); err != nil {
		fail("%s/%s: agents: %v", agentsDirectory, agentsFile, err)
	}
	if len(src.providers) == 0 {
		fail("%s/%s: providers must name at least one provider", agentsDirectory, agentsFile)
	}
	if len(src.agents) == 0 {
		fail("%s/%s: agents must name at least one agent", agentsDirectory, agentsFile)
	}
	if raw, ok := document["mcp"]; ok && len(bytes.TrimSpace(raw)) > 0 {
		src.mcp = append(json.RawMessage(nil), raw...)
	}

	machineRaw, err := os.ReadFile(filepath.Join(agentsDir, machineFile))
	if err != nil {
		fail("%s/%s: %v", agentsDirectory, machineFile, err)
	} else if m, err := machine.Parse(machineRaw); err != nil {
		fail("%s/%s: %v", agentsDirectory, machineFile, err)
	} else {
		src.machine = m
		src.machineRaw = machineRaw
	}

	for _, name := range []struct {
		file string
		into *map[string][]byte
	}{
		{repositoryFile, &src.context},
		{workflowFile, &src.context},
	} {
		data, err := os.ReadFile(filepath.Join(agentsDir, name.file))
		if err != nil {
			fail("%s/%s: %v", agentsDirectory, name.file, err)
			continue
		}
		if len(bytes.TrimSpace(data)) == 0 {
			fail("%s/%s: must not be empty", agentsDirectory, name.file)
			continue
		}
		(*name.into)[name.file] = data
	}

	rolesDir := filepath.Join(agentsDir, rolesDirectory)
	roleDirs, err := os.ReadDir(rolesDir)
	if err != nil {
		fail("%s/%s: %v", agentsDirectory, rolesDirectory, err)
	} else {
		seenRole := map[string]bool{}
		for _, entry := range roleDirs {
			if !entry.IsDir() {
				continue
			}
			seenRole[entry.Name()] = true
			if _, ok := src.agents[entry.Name()]; !ok {
				fail("%s/%s/%s: role directory has no matching agent in %s",
					agentsDirectory, rolesDirectory, entry.Name(), agentsFile)
			}
		}
		for name := range src.agents {
			if !agentName.MatchString(name) {
				fail("%s/%s: agent %q must match %s", agentsDirectory, agentsFile, name, agentName)
				continue
			}
			if !seenRole[name] {
				fail("%s/%s/%s: every agent needs a role directory", agentsDirectory, rolesDirectory, name)
				continue
			}
			files, err := readRole(filepath.Join(rolesDir, name))
			if err != nil {
				fail("%s/%s/%s: %v", agentsDirectory, rolesDirectory, name, err)
				continue
			}
			for _, required := range roleFiles {
				if _, ok := files[required]; !ok {
					fail("%s/%s/%s/%s: missing", agentsDirectory, rolesDirectory, name, required)
				}
			}
			src.roles[name] = files
		}
	}

	if src.machine != nil && len(src.agents) > 0 {
		errs = append(errs, validateMachine(src.machine, src.agents)...)
	}
	if _, ok := src.agents[routePlannerAgent]; !ok {
		fail("%s/%s: %q must be a repository-owned agent with a role directory",
			agentsDirectory, agentsFile, routePlannerAgent)
	}
	return src, errs
}

func decodeObject(raw json.RawMessage, into *map[string]json.RawMessage) error {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return errors.New("must be an object")
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return err
	}
	if *into == nil {
		return errors.New("must be an object")
	}
	for key, value := range *into {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(value, &object); err != nil || object == nil {
			return fmt.Errorf("%q must be an object", key)
		}
	}
	return nil
}

// readRole reads every regular file below one role directory. The source files
// are copied into the compiled packet as-is; a symlink is refused so a packet
// cannot borrow bytes from outside the role.
func readRole(dir string) (map[string][]byte, error) {
	files := map[string][]byte{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s: symlinks are not allowed in a repository role", rel)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s: not a regular file", rel)
		}
		if filepath.Base(rel) == packet.ManifestName {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("%s: %v", rel, err)
		}
		files[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("role directory is empty")
	}
	return files, nil
}

// validateMachine proves the machine's state agents belong to this repository
// and that its terminals use the repository terminal vocabulary.
func validateMachine(m *machine.Machine, agents map[string]json.RawMessage) []error {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	terminals := map[string]bool{}
	for _, terminal := range m.Terminal {
		terminals[terminal] = true
		if terminal == "merged" {
			fail("%s/%s: %q is a step, not a terminal; end a successful walk at %q and an operator decision at %q",
				agentsDirectory, machineFile, terminal, succeededTerminal, needsHumanTerminal)
			continue
		}
		if !terminalNames[terminal] {
			fail("%s/%s: terminal %q is not allowed; terminals are %q or %q",
				agentsDirectory, machineFile, terminal, succeededTerminal, needsHumanTerminal)
		}
	}
	if len(m.Terminal) == 0 {
		fail("%s/%s: machine declares no terminal", agentsDirectory, machineFile)
	}
	for _, required := range []string{succeededTerminal, needsHumanTerminal} {
		if !terminals[required] {
			fail("%s/%s: machine must declare terminal %q", agentsDirectory, machineFile, required)
		}
	}
	for name, state := range m.States {
		for _, agent := range state.Agents {
			if agent == routePlannerAgent {
				fail("%s/%s: state %q admits %q; the route planner plans and never acts in a step",
					agentsDirectory, machineFile, name, routePlannerAgent)
				continue
			}
			if _, ok := agents[agent]; !ok {
				fail("%s/%s: state %q admits agent %q, which %s does not define",
					agentsDirectory, machineFile, name, agent, agentsFile)
			}
		}
	}
	if m.OnExhausted != "" && !terminals[m.OnExhausted] {
		fail("%s/%s: onExhausted %q is not a declared terminal", agentsDirectory, machineFile, m.OnExhausted)
	}
	return errs
}

func validate(src *source) []error {
	var errs []error
	if src.machine == nil {
		return errs
	}
	if _, ok := src.machine.States[succeededTerminal]; !ok {
		errs = append(errs, fmt.Errorf("%s/%s: terminal %q is declared but has no state", agentsDirectory, machineFile, succeededTerminal))
	}
	if _, ok := src.machine.States[needsHumanTerminal]; !ok {
		errs = append(errs, fmt.Errorf("%s/%s: terminal %q is declared but has no state", agentsDirectory, machineFile, needsHumanTerminal))
	}
	// The catalog enforces the role mission and the contract triple, and its
	// digest view is the one the compiled configuration must match.
	if _, err := catalog.Build(filepath.Join(src.root, agentsDirectory, rolesDirectory)); err != nil {
		errs = append(errs, err)
	}
	return errs
}

// compiled is the Hartebeest configuration hc writes before it is marshalled.
type compiled struct {
	Providers     map[string]json.RawMessage `json:"providers"`
	Agents        map[string]json.RawMessage `json:"agents"`
	SpecialAgents map[string]agentRef        `json:"special-agents"`
	Instructions  map[string]packetRef       `json:"instructions"`
	Capabilities  catalogRef                 `json:"capabilities"`
	MCP           json.RawMessage            `json:"mcp,omitempty"`
}

type agentRef struct {
	Agent string `json:"agent"`
}

type packetRef struct {
	Packet string `json:"packet"`
}

type catalogRef struct {
	Catalog string `json:"catalog"`
}

func compile(src *source, destination string, force bool) error {
	if err := guardDestination(src.root, destination); err != nil {
		return err
	}
	parent := filepath.Dir(destination)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	temp, err := os.MkdirTemp(parent, ".hc-*")
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			_ = os.RemoveAll(temp)
		}
	}()

	agents := make([]string, 0, len(src.agents))
	for name := range src.agents {
		agents = append(agents, name)
	}
	sort.Strings(agents)

	instructions := map[string]packetRef{}
	for _, name := range agents {
		instructions[name] = packetRef{Packet: filepath.ToSlash(filepath.Join(compiledPackets, name))}
		if err := writePacket(temp, name, src.roles[name]); err != nil {
			return err
		}
	}
	document := compiled{
		Providers: src.providers,
		Agents:    src.agents,
		SpecialAgents: map[string]agentRef{
			routePlannerAgent: {Agent: routePlannerAgent},
		},
		Instructions: instructions,
		Capabilities: catalogRef{Catalog: compiledCatalog},
		MCP:          src.mcp,
	}
	agentsJSON, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(temp, compiledAgents), append(agentsJSON, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(temp, compiledMachine), src.machineRaw, 0o644); err != nil {
		return err
	}

	cat, err := catalog.Build(filepath.Join(src.root, agentsDirectory, rolesDirectory))
	if err != nil {
		return err
	}
	catalogJSON, err := cat.Encode()
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(temp, compiledCatalog), catalogJSON, 0o644); err != nil {
		return err
	}

	contextDir := filepath.Join(temp, compiledContext)
	if err := os.MkdirAll(contextDir, 0o755); err != nil {
		return err
	}
	for name, data := range src.context {
		if err := os.WriteFile(filepath.Join(contextDir, name), data, 0o644); err != nil {
			return err
		}
	}

	// Load the compiled configuration exactly as Hartebeest will. This proves
	// the packets, catalog, special agent and instructions resolve before the
	// output replaces anything.
	configuration, err := config.Load(filepath.Join(temp, compiledAgents))
	if err != nil {
		return fmt.Errorf("compiled configuration refused: %w", err)
	}
	if got := configuration.RoutePlannerAgent(); got != routePlannerAgent {
		return fmt.Errorf("compiled configuration route-planner is %q, want %q", got, routePlannerAgent)
	}
	if _, err := machine.Load(filepath.Join(temp, compiledMachine)); err != nil {
		return fmt.Errorf("compiled machine refused: %w", err)
	}
	for _, name := range agents {
		if _, err := packet.Load(filepath.Join(temp, compiledPackets, name)); err != nil {
			return fmt.Errorf("compiled packet %q refused: %w", name, err)
		}
	}
	projection, err := configuration.Projection()
	if err != nil {
		return fmt.Errorf("compiled projection refused: %w", err)
	}
	if err := os.WriteFile(filepath.Join(temp, compiledProjection), append(projection, '\n'), 0o644); err != nil {
		return err
	}

	if info, err := os.Stat(destination); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("%s exists and is not a directory", destination)
		}
		empty, err := isEmptyDir(destination)
		if err != nil {
			return err
		}
		if !empty {
			if !force {
				return fmt.Errorf("%s is not empty; pass --force to replace it", destination)
			}
			if err := os.RemoveAll(destination); err != nil {
				return err
			}
		} else if err := os.Remove(destination); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(temp, destination); err != nil {
		return err
	}
	// The temp directory is now the destination; do not remove it on return.
	done = true
	return nil
}

func writePacket(root, agent string, files map[string][]byte) error {
	dir := filepath.Join(root, compiledPackets, agent)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	ordered := orderRoleFiles(names)
	manifest := packet.Manifest{
		Version:     1,
		Role:        agent,
		Sources:     []packet.Source{{ID: "packet", Root: ".", Dirty: false}},
		Entrypoints: []string{"role.md"},
		Order:       ordered,
		References:  []packet.Reference{},
	}
	for _, name := range ordered {
		data := files[name]
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o755); err != nil {
			return err
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		manifest.Files = append(manifest.Files, packet.File{
			ID:     strings.TrimSuffix(strings.ReplaceAll(filepath.ToSlash(name), "/", "-"), filepath.Ext(name)),
			Source: "packet",
			Path:   filepath.ToSlash(name),
			SHA256: hex.EncodeToString(sum[:]),
		})
	}
	body, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, packet.ManifestName), append(body, '\n'), 0o644)
}

// orderRoleFiles puts the four contract files first, in their declared order,
// then any role-local supporting files in lexical order.
func orderRoleFiles(names []string) []string {
	seen := map[string]bool{}
	ordered := make([]string, 0, len(names))
	for _, required := range roleFiles {
		if _, ok := findName(names, required); ok {
			ordered = append(ordered, required)
			seen[required] = true
		}
	}
	for _, name := range names {
		if !seen[name] {
			ordered = append(ordered, name)
		}
	}
	return ordered
}

func findName(names []string, want string) (string, bool) {
	for _, name := range names {
		if name == want {
			return name, true
		}
	}
	return "", false
}

func guardDestination(root, destination string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	destination, err = filepath.Abs(destination)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, destination)
	if err != nil {
		return err
	}
	if rel == "." {
		return fmt.Errorf("output must not be the repository root")
	}
	if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		if rel == agentsDirectory || strings.HasPrefix(rel, agentsDirectory+string(filepath.Separator)) {
			return fmt.Errorf("output must not be inside %s", agentsDirectory)
		}
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		// Output outside the repository is allowed, unless it is an ancestor
		// of the source tree: --force must never be able to delete the
		// repository that holds the .agents/ source.
		back, err := filepath.Rel(destination, root)
		if err != nil {
			return err
		}
		if back != ".." && !strings.HasPrefix(back, ".."+string(filepath.Separator)) {
			return fmt.Errorf("output must not be an ancestor of the repository root")
		}
		return nil
	}
	return nil
}

func isEmptyDir(path string) (bool, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return false, err
	}
	return len(entries) == 0, nil
}
