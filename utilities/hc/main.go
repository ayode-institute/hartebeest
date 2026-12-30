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
//	.agents/agents.json                 providers and agents (a Klipspringer agents.json)
//	.agents/machine.json                legacy single state machine
//	.agents/state-machines/<name>.json  standard state machine directory
//	.agents/roles/<agent>/              role.md, preconditions.md, postconditions.md,
//	                                    invariants.md, plus any role-local supporting files
//	.agents/repository.md               this repository's layout, commands and prerequisites
//	                                    (falls back to AGENTS.md at the repository root)
//	.agents/workflow.md                 the normative description of the process
//	                                    (falls back to .agents/README.md)
//
// validate checks the source files. compile produces the Hartebeest-owned
// nodes (special-agents, instructions, capabilities), a packet manifest per
// role, the derived catalog, and the Blesbok projection. The source tree is
// never modified.
package main

import (
	"bytes"
	"context"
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
	"time"

	"github.com/ayode-institute/hartebeest/internal/catalog"
	"github.com/ayode-institute/hartebeest/internal/config"
	"github.com/ayode-institute/hartebeest/internal/lifecycle"
	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/packet"
)

const (
	agentsDirectory        = ".agents"
	agentsFile             = "agents.json"
	machineFile            = "machine.json"
	stateMachinesDirectory = "state-machines"
	rolesDirectory         = "roles"
	repositoryFile         = "repository.md"
	workflowFile           = "workflow.md"
	agentsReadmeFile       = "README.md"

	compiledAgents     = "agents.json"
	compiledMachine    = "machine.json"
	compiledCatalog    = "catalog.json"
	compiledProjection = "projection.json"
	compiledPackets    = "packets"
	compiledContext    = "context"
	compiledBoard      = "board"

	boardDirectory    = "board"
	boardMapFile      = "transition-map.json"
	boardHandlersFile = "transition-handlers.json"
	boardAdaptorFile  = "transition-adaptor.py"
	boardHookFile     = "enqueue-transition.sh"

	routePlannerAgent = "route-planner"
	closedTerminal    = "closed"
	dispositionState  = "disposition"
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
// terminal state. This repository has one terminal, closed; the holding state
// is disposition. "merged" is a step, never a terminal.
var terminalNames = map[string]bool{
	closedTerminal: true,
}

// source is the validated repository workflow hc reads.
type source struct {
	root          string
	providers     map[string]json.RawMessage
	agents        map[string]json.RawMessage
	mcp           json.RawMessage
	machine       *machine.Machine
	machineRaw    []byte
	machinePath   string
	routePlanner  string
	specialAgents map[string]agentRef
	roles         map[string]map[string][]byte
	context       map[string][]byte
	board         map[string]boardFile
	boardEnabled  bool
}

// boardFile is one project-owned board artifact copied into the compiled tree.
type boardFile struct {
	data []byte
	mode fs.FileMode
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

const usage = `hc — compile a repository's .agents/ workflow for Hartebeest.

usage:
  hc validate           [--root DIR] [--machine NAME]
                                        validate the repository's .agents/ files
  hc compile            [--root DIR] [--machine NAME] [--output DIR] [--force]
                                        validate and write the compiled files
  hc create-projection  [--root DIR] [--machine NAME] [--output FILE]
                                        write the Blesbok projection only
  hc help                               print this text

The source is <root>/.agents/ by default. A repository may declare one state
machine in .agents/machine.json or one or more in .agents/state-machines/;
--machine NAME selects NAME.json from the latter directory. compile writes
<root>/.build/hc/ by default, or the directory named by --output.
create-projection writes to standard output unless --output names a file. The
source tree is never modified. --force replaces a non-empty output directory.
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
	case "create-projection":
		return createProjectionCommand(args[1:], stdout, stderr)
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
	machineName := set.String("machine", "", "state machine name under .agents/state-machines/")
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
	src, errs := load(absolute, *machineName)
	if len(errs) == 0 {
		errs = validate(src)
	}
	if len(errs) > 0 {
		report(stderr, errs)
		return 1
	}
	fmt.Fprintf(stdout, "valid %s: %d agents, %d states, terminals %s\n",
		absolute, len(src.agents), len(src.machine.States), strings.Join(src.machine.TerminalStates, ", "))
	return 0
}

func compileCommand(args []string, stdout, stderr io.Writer) int {
	set := flag.NewFlagSet("compile", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	root := set.String("root", ".", "repository root holding .agents/")
	machineName := set.String("machine", "", "state machine name under .agents/state-machines/")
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
	src, errs := load(absolute, *machineName)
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
		destination, len(src.agents), len(src.machine.States), strings.Join(src.machine.TerminalStates, ", "))
	return 0
}

func createProjectionCommand(args []string, stdout, stderr io.Writer) int {
	set := flag.NewFlagSet("create-projection", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	root := set.String("root", ".", "repository root holding .agents/")
	machineName := set.String("machine", "", "state machine name under .agents/state-machines/")
	output := set.String("output", "", "write the projection here instead of standard output")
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
	src, errs := load(absolute, *machineName)
	if len(errs) == 0 {
		errs = validate(src)
	}
	if len(errs) > 0 {
		report(stderr, errs)
		return 1
	}
	// Build the full compiled tree in a private directory; the projection is
	// derived from the configuration Hartebeest will actually load, not from a
	// second reading of agents.json.
	temp, err := os.MkdirTemp("", "hc-projection-*")
	if err != nil {
		fmt.Fprintf(stderr, "hc: %v\n", err)
		return 1
	}
	defer os.RemoveAll(temp)
	projection, err := buildCompiled(src, temp)
	if err != nil {
		fmt.Fprintf(stderr, "hc: %v\n", err)
		return 1
	}
	if strings.TrimSpace(*output) == "" {
		if _, err := stdout.Write(append(projection, '\n')); err != nil {
			fmt.Fprintf(stderr, "hc: %v\n", err)
			return 1
		}
		return 0
	}
	destination := *output
	if !filepath.IsAbs(destination) {
		destination = filepath.Join(absolute, destination)
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		fmt.Fprintf(stderr, "hc: %v\n", err)
		return 1
	}
	if err := os.WriteFile(destination, append(projection, '\n'), 0o644); err != nil {
		fmt.Fprintf(stderr, "hc: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "projection %s\n", destination)
	return 0
}

func report(stderr io.Writer, errs []error) {
	for _, err := range errs {
		fmt.Fprintf(stderr, "hc: %v\n", err)
	}
}

// load reads the repository workflow. It returns every error it can report in
// one pass so an author fixes a set, not one line per run.
func load(root, machineName string) (*source, []error) {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil, []error{fmt.Errorf("%s: not a readable directory", root)}
	}
	agentsDir := filepath.Join(root, agentsDirectory)
	src := &source{
		root:          root,
		roles:         map[string]map[string][]byte{},
		context:       map[string][]byte{},
		board:         map[string]boardFile{},
		specialAgents: map[string]agentRef{},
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
	if len(src.agents) > 0 {
		src.agents = rewriteAgentSchemas(root, agentsDir, src.agents)
		special, planner, specialErrs := resolveSpecialAgents(src.agents)
		if len(specialErrs) > 0 {
			fail("%s/%s: %v", agentsDirectory, agentsFile, specialErrs[0])
		} else {
			src.specialAgents = special
			src.routePlanner = planner
		}
	}

	_, machineDisplay, machineRaw, err := selectMachine(agentsDir, machineName)
	if err != nil {
		fail("%s", err)
	} else if m, err := machine.Parse(machineRaw); err != nil {
		fail("%s: %v", machineDisplay, err)
	} else {
		src.machine = m
		src.machineRaw = machineRaw
		src.machinePath = machineDisplay
	}

	for _, contextFile := range []struct {
		name       string
		candidates []string
	}{
		{repositoryFile, []string{
			filepath.Join(agentsDirectory, repositoryFile),
			"AGENTS.md",
		}},
		{workflowFile, []string{
			filepath.Join(agentsDirectory, workflowFile),
			filepath.Join(agentsDirectory, agentsReadmeFile),
		}},
	} {
		var data []byte
		var sourceName string
		for _, candidate := range contextFile.candidates {
			path := filepath.Join(root, candidate)
			raw, err := os.ReadFile(path)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				fail("%s: %v", candidate, err)
				data = nil
				sourceName = candidate
				break
			}
			data = raw
			sourceName = candidate
			break
		}
		if sourceName == "" {
			fail("%s: must be present (also accepts %s)", contextFile.candidates[0], contextFile.candidates[1])
			continue
		}
		if data == nil {
			continue
		}
		if len(bytes.TrimSpace(data)) == 0 {
			fail("%s: must not be empty", sourceName)
			continue
		}
		src.context[contextFile.name] = data
	}

	boardDir := filepath.Join(agentsDir, boardDirectory)
	if info, err := os.Stat(boardDir); err == nil {
		if !info.IsDir() {
			fail("%s/%s: not a directory", agentsDirectory, boardDirectory)
		} else {
			for _, name := range []string{boardMapFile, boardHandlersFile, boardAdaptorFile, boardHookFile} {
				path := filepath.Join(boardDir, name)
				info, err := os.Stat(path)
				if err != nil {
					fail("%s/%s/%s: %v", agentsDirectory, boardDirectory, name, err)
					continue
				}
				if !info.Mode().IsRegular() {
					fail("%s/%s/%s: not a regular file", agentsDirectory, boardDirectory, name)
					continue
				}
				data, err := os.ReadFile(path)
				if err != nil {
					fail("%s/%s/%s: %v", agentsDirectory, boardDirectory, name, err)
					continue
				}
				src.board[name] = boardFile{data: data, mode: info.Mode().Perm()}
			}
			if data, ok := src.board[boardMapFile]; ok {
				var mapDocument struct {
					Enabled bool `json:"enabled"`
				}
				if err := json.Unmarshal(data.data, &mapDocument); err != nil {
					fail("%s/%s/%s: invalid JSON: %v", agentsDirectory, boardDirectory, boardMapFile, err)
				} else {
					src.boardEnabled = mapDocument.Enabled
				}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		fail("%s/%s: %v", agentsDirectory, boardDirectory, err)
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

	if src.machine != nil && len(src.agents) > 0 && src.routePlanner != "" {
		errs = append(errs, validateMachine(src.machine, src.agents, src.machinePath, src.routePlanner)...)
	}
	return src, errs
}

// selectMachine resolves the state machine source. The standard layout is
// .agents/state-machines/<name>.json; a repository may instead keep the
// historical single .agents/machine.json. --machine selects one file from the
// directory when more than one machine exists.
func selectMachine(agentsDir, selector string) (string, string, []byte, error) {
	legacy := filepath.Join(agentsDir, machineFile)
	directory := filepath.Join(agentsDir, stateMachinesDirectory)

	legacyInfo, legacyErr := os.Stat(legacy)
	dirInfo, dirErr := os.Stat(directory)
	if dirErr != nil && !errors.Is(dirErr, os.ErrNotExist) {
		return "", "", nil, fmt.Errorf("%s/%s: %v", agentsDirectory, stateMachinesDirectory, dirErr)
	}
	if dirErr == nil && !dirInfo.IsDir() {
		return "", "", nil, fmt.Errorf("%s/%s: not a directory", agentsDirectory, stateMachinesDirectory)
	}
	hasDirectory := dirErr == nil
	if hasDirectory {
		if legacyErr == nil && legacyInfo != nil {
			return "", "", nil, fmt.Errorf("both %s/%s and %s/%s/ exist; keep one state machine layout",
				agentsDirectory, machineFile, agentsDirectory, stateMachinesDirectory)
		}
		entries, err := os.ReadDir(directory)
		if err != nil {
			return "", "", nil, fmt.Errorf("%s/%s: %v", agentsDirectory, stateMachinesDirectory, err)
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return "", "", nil, fmt.Errorf("%s/%s/%s: symlinks are not allowed", agentsDirectory, stateMachinesDirectory, entry.Name())
			}
			if !entry.Type().IsRegular() {
				return "", "", nil, fmt.Errorf("%s/%s/%s: not a regular file", agentsDirectory, stateMachinesDirectory, entry.Name())
			}
			names = append(names, entry.Name())
		}
		sort.Strings(names)
		if len(names) == 0 {
			return "", "", nil, fmt.Errorf("%s/%s: no *.json state machine", agentsDirectory, stateMachinesDirectory)
		}
		chosen := ""
		if selector != "" {
			wanted := selector
			if !strings.HasSuffix(wanted, ".json") {
				wanted += ".json"
			}
			for _, name := range names {
				if name == wanted {
					chosen = name
					break
				}
			}
			if chosen == "" {
				stems := make([]string, 0, len(names))
				for _, name := range names {
					stems = append(stems, strings.TrimSuffix(name, ".json"))
				}
				return "", "", nil, fmt.Errorf("%s/%s: state machine %q not found (available: %s)",
					agentsDirectory, stateMachinesDirectory, selector, strings.Join(stems, ", "))
			}
		} else if len(names) == 1 {
			chosen = names[0]
		} else {
			stems := make([]string, 0, len(names))
			for _, name := range names {
				stems = append(stems, strings.TrimSuffix(name, ".json"))
			}
			return "", "", nil, fmt.Errorf("%s/%s: multiple state machines (%s); choose one with --machine NAME",
				agentsDirectory, stateMachinesDirectory, strings.Join(stems, ", "))
		}
		path := filepath.Join(directory, chosen)
		display := filepath.ToSlash(filepath.Join(agentsDirectory, stateMachinesDirectory, chosen))
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", "", nil, fmt.Errorf("%s: %v", display, err)
		}
		return path, display, raw, nil
	}
	if selector != "" {
		return "", "", nil, fmt.Errorf("%s/%s: --machine requires the %s/ directory",
			agentsDirectory, machineFile, stateMachinesDirectory)
	}
	display := filepath.ToSlash(filepath.Join(agentsDirectory, machineFile))
	raw, err := os.ReadFile(legacy)
	if err != nil {
		return "", "", nil, fmt.Errorf("%s: %v", display, err)
	}
	return legacy, display, raw, nil
}

// rewriteAgentSchemas points declared step contracts at the compiled packet
// copy of the schema. A source path may be repository-root relative (the
// .agents/roles/... form) or .agents/ relative (roles/...). A path already
// resolving inside its role tree is rewritten to packets/<agent>/<path>; a
// path resolving elsewhere is left untouched so the existing configuration
// rules can report it.
func rewriteAgentSchemas(root, agentsDir string, agents map[string]json.RawMessage) map[string]json.RawMessage {
	rewritten := make(map[string]json.RawMessage, len(agents))
	for name, raw := range agents {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			rewritten[name] = raw
			continue
		}
		changed := false
		for _, key := range []string{"entrySchema", "exitSchema"} {
			rawRef, ok := fields[key]
			if !ok {
				continue
			}
			var ref string
			if err := json.Unmarshal(rawRef, &ref); err != nil || ref == "" || filepath.IsAbs(ref) {
				continue
			}
			resolved := ""
			for _, candidate := range []string{
				filepath.Join(root, filepath.FromSlash(ref)),
				filepath.Join(agentsDir, filepath.FromSlash(ref)),
			} {
				info, err := os.Stat(candidate)
				if err == nil && info.Mode().IsRegular() {
					resolved = candidate
					break
				}
			}
			if resolved == "" {
				continue
			}
			roleDir := filepath.Join(agentsDir, rolesDirectory, name)
			rel, err := filepath.Rel(roleDir, resolved)
			if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
			compiled := filepath.ToSlash(filepath.Join(compiledPackets, name, rel))
			encoded, err := json.Marshal(compiled)
			if err != nil || string(encoded) == string(rawRef) {
				continue
			}
			fields[key] = encoded
			changed = true
		}
		if !changed {
			rewritten[name] = raw
			continue
		}
		body, err := json.Marshal(fields)
		if err != nil {
			rewritten[name] = raw
			continue
		}
		rewritten[name] = body
	}
	return rewritten
}

// resolveSpecialAgents maps each special role to its ordinary agent. The
// repository's published names are preferred, then the fleet's agent-<role>
// prefix; transition-validator also accepts the legacy supervisor names.
// route-planner is required; transition-validator and arbiter are optional.
func resolveSpecialAgents(agents map[string]json.RawMessage) (map[string]agentRef, string, []error) {
	specs := []struct {
		role       string
		candidates []string
		required   bool
	}{
		{routePlannerAgent, []string{routePlannerAgent, "agent-" + routePlannerAgent}, true},
		{"transition-validator", []string{"transition-validator", "agent-transition-validator", "supervisor", "agent-supervisor"}, false},
		{"arbiter", []string{"arbiter", "agent-arbiter"}, false},
	}
	resolved := map[string]agentRef{}
	planner := ""
	var errs []error
	for _, spec := range specs {
		found := ""
		for _, candidate := range spec.candidates {
			if _, ok := agents[candidate]; ok {
				found = candidate
				break
			}
		}
		if found == "" {
			if spec.required {
				errs = append(errs, fmt.Errorf("%q must be a repository-owned agent with a role directory", spec.role))
			}
			continue
		}
		resolved[spec.role] = agentRef{Agent: found}
		if spec.role == routePlannerAgent {
			planner = found
		}
	}
	return resolved, planner, errs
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
			if filepath.ToSlash(rel) == "tools" {
				return fs.SkipDir
			}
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
		if lifecycle.IsScript(filepath.ToSlash(rel)) {
			if err := lifecycle.SourceExecutableCheck(path); err != nil {
				return fmt.Errorf("%s: %v", rel, err)
			}
			sum := sha256.Sum256(data)
			script := lifecycle.Script{Name: rel, Path: path, SHA256: hex.EncodeToString(sum[:])}
			if result := lifecycle.ValidateSyntax(context.Background(), script, 10*time.Second); result.Err != nil {
				return fmt.Errorf("%s: bash syntax validation failed: %v", rel, result.Err)
			}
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
func validateMachine(m *machine.Machine, agents map[string]json.RawMessage, machinePath, routePlanner string) []error {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	terminals := map[string]bool{}
	for _, terminal := range m.TerminalStates {
		terminals[terminal] = true
		if terminal == "merged" {
			fail("%s: %q is a step, not a terminal; end every route at %q",
				machinePath, terminal, closedTerminal)
			continue
		}
		if !terminalNames[terminal] {
			fail("%s: terminal %q is not allowed; the only terminal is %q",
				machinePath, terminal, closedTerminal)
		}
	}
	if len(m.TerminalStates) == 0 {
		fail("%s: machine declares no terminal", machinePath)
	}
	if !terminals[closedTerminal] {
		fail("%s: machine must declare terminal %q", machinePath, closedTerminal)
	}
	if !m.IsHolding(dispositionState) {
		fail("%s: machine must declare %q as a holding state", machinePath, dispositionState)
	}
	for name, state := range m.States {
		for _, agent := range state.Agents {
			if agent == routePlanner {
				fail("%s: state %q admits %q; the route planner plans and never acts in a step",
					machinePath, name, routePlanner)
				continue
			}
			if _, ok := agents[agent]; !ok {
				fail("%s: state %q admits agent %q, which %s does not define",
					machinePath, name, agent, agentsFile)
			}
		}
	}
	if m.OnExhausted != "" && !m.IsHolding(m.OnExhausted) {
		fail("%s: onExhausted %q must name a declared holding state", machinePath, m.OnExhausted)
	}
	return errs
}

func validate(src *source) []error {
	var errs []error
	if src.machine == nil {
		return errs
	}
	if _, ok := src.machine.States[closedTerminal]; !ok {
		errs = append(errs, fmt.Errorf("%s: terminal %q is declared but has no state", src.machinePath, closedTerminal))
	}
	if _, ok := src.machine.States[dispositionState]; !ok {
		errs = append(errs, fmt.Errorf("%s: holding state %q is declared but has no state", src.machinePath, dispositionState))
	}
	// The catalog enforces the role mission and the contract triple, and its
	// digest view is the one the compiled configuration must match.
	if _, err := catalog.Build(filepath.Join(src.root, agentsDirectory, rolesDirectory)); err != nil {
		errs = append(errs, err)
	}
	errs = append(errs, validateBoard(src)...)
	return errs
}

type transitionMap struct {
	Version        int                       `json:"version"`
	Enabled        bool                      `json:"enabled"`
	Provider       string                    `json:"provider"`
	Hook           transitionHook            `json:"hook"`
	Project        json.RawMessage           `json:"project"`
	EntrainedLabel string                    `json:"entrainedLabel"`
	Edges          map[string]transitionRule `json:"edges"`
	Stops          transitionStops           `json:"stops"`
}

type transitionHook struct {
	Program        string `json:"program"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
}

type transitionRule struct {
	Status    string `json:"status"`
	Entrained string `json:"entrained"`
}

type transitionStops struct {
	RemoveEntrainedLabel bool     `json:"removeEntrainedLabel"`
	TerminalStates       []string `json:"terminalStates"`
}

type boardProject struct {
	Owner         string            `json:"owner"`
	Number        int               `json:"number"`
	ID            string            `json:"id"`
	StatusFieldID string            `json:"statusFieldId"`
	StatusOptions map[string]string `json:"statusOptions"`
}

type boardHandler struct {
	Kind     string `json:"kind"`
	Program  string `json:"program"`
	TTL      int    `json:"ttlSeconds"`
	Attempts int    `json:"maxAttempts"`
}

// validateBoard proves the optional project-owned board feature is internally
// coherent. An absent .agents/board/ is the normal disabled state; a present
// one must be complete and, when enabled, must cover every non-terminal machine
// edge.
func validateBoard(src *source) []error {
	if len(src.board) == 0 {
		return nil
	}
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	where := func(name string) string { return agentsDirectory + "/" + boardDirectory + "/" + name }

	var document transitionMap
	if err := json.Unmarshal(src.board[boardMapFile].data, &document); err != nil {
		fail("%s: invalid JSON: %v", where(boardMapFile), err)
		return errs
	}
	if document.Version != 1 {
		fail("%s: version must be 1", where(boardMapFile))
	}
	for _, name := range []string{boardAdaptorFile, boardHookFile} {
		file, ok := src.board[name]
		if !ok {
			fail("%s: missing", where(name))
			continue
		}
		if file.mode&0o111 == 0 {
			fail("%s: must be executable", where(name))
		}
	}

	var handlers []boardHandler
	if err := json.Unmarshal(src.board[boardHandlersFile].data, &handlers); err != nil {
		fail("%s: invalid JSON: %v", where(boardHandlersFile), err)
	} else {
		if document.Enabled && len(handlers) == 0 {
			fail("%s: enabled board declares no handler", where(boardHandlersFile))
		}
		for _, handler := range handlers {
			if strings.TrimSpace(handler.Kind) == "" {
				fail("%s: every handler needs a kind", where(boardHandlersFile))
			}
			if strings.TrimSpace(handler.Program) == "" {
				fail("%s: handler %q needs a program", where(boardHandlersFile), handler.Kind)
				continue
			}
			path := handler.Program
			if !filepath.IsAbs(path) {
				path = filepath.Join(src.root, path)
			}
			if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
				fail("%s: handler %q program %s is not a regular file", where(boardHandlersFile), handler.Kind, handler.Program)
			}
		}
	}

	if !document.Enabled {
		return errs
	}
	if len(bytes.TrimSpace(document.Project)) == 0 {
		fail("%s: enabled board declares no project", where(boardMapFile))
	}
	var project boardProject
	if len(bytes.TrimSpace(document.Project)) > 0 {
		if err := json.Unmarshal(document.Project, &project); err != nil {
			fail("%s: project: %v", where(boardMapFile), err)
		}
	}
	if strings.TrimSpace(document.EntrainedLabel) == "" {
		fail("%s: enabled board declares no entrainedLabel", where(boardMapFile))
	}
	if strings.TrimSpace(document.Provider) == "" {
		fail("%s: enabled board declares no provider", where(boardMapFile))
	}
	hook := strings.TrimSpace(document.Hook.Program)
	if hook == "" {
		hook = ".agents/board/enqueue-transition.sh"
	}
	if !filepath.IsAbs(hook) {
		hook = filepath.Join(src.root, hook)
	}
	if info, err := os.Stat(hook); err != nil || !info.Mode().IsRegular() {
		fail("%s: hook %s is not a regular file", where(boardMapFile), document.Hook.Program)
	} else if info.Mode().Perm()&0o111 == 0 {
		fail("%s: hook %s is not executable", where(boardMapFile), document.Hook.Program)
	}
	if project.Owner == "" || project.Number == 0 || project.ID == "" || project.StatusFieldID == "" || len(project.StatusOptions) == 0 {
		fail("%s: enabled board project must declare owner, number, id, statusFieldId and statusOptions", where(boardMapFile))
	}
	terminals := map[string]bool{}
	for _, terminal := range src.machine.TerminalStates {
		terminals[terminal] = true
	}
	stops := map[string]bool{}
	for _, terminal := range document.Stops.TerminalStates {
		if !terminals[terminal] {
			fail("%s: stops.terminalStates names %q, which the machine does not declare terminal", where(boardMapFile), terminal)
		}
		stops[terminal] = true
	}
	machineEdges := map[string]bool{}
	for from, state := range src.machine.States {
		for _, edge := range state.Next {
			machineEdges[from+"->"+edge.To] = true
		}
	}
	for edge, rule := range document.Edges {
		if !machineEdges[edge] {
			fail("%s: edge %q is not declared by %s", where(boardMapFile), edge, src.machinePath)
		}
		if rule.Status != "" {
			if _, ok := project.StatusOptions[rule.Status]; !ok {
				fail("%s: edge %q names status %q, which the project does not declare", where(boardMapFile), edge, rule.Status)
			}
		}
		if rule.Entrained != "" && rule.Entrained != "add" {
			fail("%s: edge %q has entrained %q, want add or empty", where(boardMapFile), edge, rule.Entrained)
		}
	}
	for edge := range machineEdges {
		parts := strings.SplitN(edge, "->", 2)
		if len(parts) != 2 || stops[parts[1]] {
			continue
		}
		if _, ok := document.Edges[edge]; !ok {
			fail("%s: enabled board has no rule for machine edge %q", where(boardMapFile), edge)
		}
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

	if _, err := buildCompiled(src, temp); err != nil {
		return err
	}
	if err := writeProvenance(src.root, temp); err != nil {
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

// buildCompiled writes the complete compiled tree into dir and returns the
// Blesbok projection. It does not touch the source and does not manage the
// destination: compile stages it, create-projection keeps only the projection.
func buildCompiled(src *source, dir string) ([]byte, error) {
	agents := make([]string, 0, len(src.agents))
	for name := range src.agents {
		agents = append(agents, name)
	}
	sort.Strings(agents)

	instructions := map[string]packetRef{}
	for _, name := range agents {
		instructions[name] = packetRef{Packet: filepath.ToSlash(filepath.Join(compiledPackets, name))}
		if err := writePacket(dir, name, src.roles[name]); err != nil {
			return nil, err
		}
	}
	document := compiled{
		Providers:     src.providers,
		Agents:        src.agents,
		SpecialAgents: src.specialAgents,
		Instructions:  instructions,
		Capabilities:  catalogRef{Catalog: compiledCatalog},
		MCP:           src.mcp,
	}
	agentsJSON, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, compiledAgents), append(agentsJSON, '\n'), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, compiledMachine), src.machineRaw, 0o644); err != nil {
		return nil, err
	}

	cat, err := catalog.Build(filepath.Join(src.root, agentsDirectory, rolesDirectory))
	if err != nil {
		return nil, err
	}
	catalogJSON, err := cat.Encode()
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, compiledCatalog), catalogJSON, 0o644); err != nil {
		return nil, err
	}

	contextDir := filepath.Join(dir, compiledContext)
	if err := os.MkdirAll(contextDir, 0o755); err != nil {
		return nil, err
	}
	for name, data := range src.context {
		if err := os.WriteFile(filepath.Join(contextDir, name), data, 0o644); err != nil {
			return nil, err
		}
	}

	if len(src.board) > 0 {
		boardDir := filepath.Join(dir, compiledBoard)
		if err := os.MkdirAll(boardDir, 0o755); err != nil {
			return nil, err
		}
		for name, file := range src.board {
			path := filepath.Join(boardDir, name)
			if err := os.WriteFile(path, file.data, file.mode); err != nil {
				return nil, err
			}
			if err := os.Chmod(path, file.mode); err != nil {
				return nil, err
			}
		}
	}

	// Load the compiled configuration exactly as Hartebeest will. This proves
	// the packets, catalog, special agent and instructions resolve before the
	// output replaces anything.
	configuration, err := config.Load(filepath.Join(dir, compiledAgents))
	if err != nil {
		return nil, fmt.Errorf("compiled configuration refused: %w", err)
	}
	if got := configuration.RoutePlannerAgent(); got != src.routePlanner {
		return nil, fmt.Errorf("compiled configuration route-planner is %q, want %q", got, src.routePlanner)
	}
	if _, err := machine.Load(filepath.Join(dir, compiledMachine)); err != nil {
		return nil, fmt.Errorf("compiled machine refused: %w", err)
	}
	for _, name := range agents {
		if _, err := packet.Load(filepath.Join(dir, compiledPackets, name)); err != nil {
			return nil, fmt.Errorf("compiled packet %q refused: %w", name, err)
		}
	}
	projection, err := configuration.Projection()
	if err != nil {
		return nil, fmt.Errorf("compiled projection refused: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, compiledProjection), append(projection, '\n'), 0o644); err != nil {
		return nil, err
	}
	return projection, nil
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
		mode := os.FileMode(0o644)
		if lifecycle.IsScript(name) {
			mode = 0o755
		}
		if err := os.WriteFile(path, data, mode); err != nil {
			return err
		}
		if err := os.Chmod(path, mode); err != nil {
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
