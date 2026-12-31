// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package route validates the planner's answer against the machine it planned on.
//
// The planner is a special agent: it chooses the walk, and it never takes a step.
// Its answer is untrusted data — strict decode, bounded size, validated against the
// machine and the configuration — and a refusal is a first-class result that names
// the rule and the offending step. Nothing is repaired silently.
//
// A route is a graph, not a list. The planner names the states in scope and the
// objective for each, and it acknowledges the edges those states carry; the
// machine owns the edges and their guards, so a route can neither invent a
// branch nor drop one. Which of them fires is decided at run time, from the
// evidence the state produced.
package route

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/ayode-institute/hartebeest/internal/announcement"
	"strings"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

// ErrRoute classifies every route this package refuses.
var ErrRoute = errors.New("route refused")

const (
	maxBytes  = 1 << 20
	maxStates = 64
)

// MachineRef binds a route to the machine it was planned on.
type MachineRef struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	SHA256  string `json:"sha256"`
}

// Step is one state in scope: which admitted agent acts in it, and to what end.
type Step struct {
	Agent     string `json:"agent"`
	Objective string `json:"objective"`
	// MCP names the MCP servers this step requires, chosen from the set its
	// agent is permitted. A server named here is launched for the step; a step
	// that names none gets none.
	MCP []string `json:"mcp,omitempty"`
	// Locks names the resources this step holds a Kudu lease on. The first
	// locked step of a route declares the segment's whole key set; later locked
	// steps declare the same set or a subset, because a lease is taken once for
	// the segment and the same id is handed to every step in it.
	Locks []string `json:"locks,omitempty"`
	// Spec freezes the api-check selection this step executes (issue #8474).
	// The selector derives the proposal; the planner may widen it; R12 freezes
	// the result and the execution proves the same digest ran.
	Spec *StepSpec `json:"spec,omitempty"`
	// WorkloadCGroup and ConcurrencyLimitGroup are copied from the machine
	// state by Hartebeest. They are resource-control keys, not planner choices.
	WorkloadCGroup        string `json:"workloadCGroup,omitempty"`
	ConcurrencyLimitGroup string `json:"concurrencyLimitGroup,omitempty"`
}

// ApplyMachineWorkload copies each step's declared workload cgroup profile and
// concurrency limit group from the machine state. It reports whether a field
// changed.
func (r *Route) ApplyMachineWorkload(m *machine.Machine) bool {
	changed := false
	for name, step := range r.Steps {
		state := m.States[name]
		if step.WorkloadCGroup != state.WorkloadCGroup {
			step.WorkloadCGroup = state.WorkloadCGroup
			changed = true
		}
		if step.ConcurrencyLimitGroup != state.ConcurrencyLimitGroup {
			step.ConcurrencyLimitGroup = state.ConcurrencyLimitGroup
			changed = true
		}
		r.Steps[name] = step
	}
	return changed
}

// Route is one planned walk from the machine's start state to a terminal state.
//
// Steps declares the states in scope and their objectives; Edges acknowledges
// the machine's edges among them; Terminal names the terminal state(s) the walk
// may end in. The path through the graph is not recorded here, because it is
// not knowable until each state has produced its evidence.
type Route struct {
	Version      int                        `json:"version"`
	Prompt       string                     `json:"prompt"`
	Context      string                     `json:"context,omitempty"`
	Announcement *announcement.Announcement `json:"announcement,omitempty"`
	Machine      MachineRef                 `json:"machine"`
	Entry        string                     `json:"entry"`
	Steps        map[string]Step            `json:"steps"`
	Edges        []string                   `json:"edges"`
	// NodeLeases are the plan's lease SPANS, anchored on states (see NodeLease).
	// A route with spans needs no per-step `locks`: the schedule says when each key
	// is held, and the holder adjusts one lease as spans open and close.
	NodeLeases []NodeLease `json:"nodeLeases,omitempty"`
	// LeaseChoices declares N-way named option sets (N >= 1). A NodeLease span
	// may reference a set instead of fixed leases; the executor binds one option
	// per span for the run and acquires that option's complete key set atomically.
	LeaseChoices []LeaseChoiceSet `json:"leaseChoices,omitempty"`
	Terminal     []string         `json:"terminal,omitempty"`
	Rationale    string           `json:"rationale"`

	Path   string `json:"-"`
	Digest string `json:"-"`
}

// Options supplies the facts a route can be checked against beyond the machine.
type Options struct {
	// Agents is the configuration's agent keys. Empty skips R4's packet check.
	Agents []string
	// SpecialAgent is the planner's own key: it plans, it never executes a step.
	SpecialAgent string
	// Prompt is the operator prompt the route must quote byte for byte. The
	// planner harness fills that member before validation; an externally supplied
	// route must already carry it. Empty skips R8.
	Prompt string
	// Leases is each agent's permitted lease keys, from the configuration: the plan
	// chooses WHEN a key is held, the configuration limits WHAT an agent may require.
	Leases map[string][]string
	// MCP is each agent's permitted server subset, from the configuration. A
	// step that declares servers is refused when this is empty, because an
	// unchecked declaration is not a permission.
	MCP map[string][]string
	// Surface is the harness's request fact for a selection-freezing route: the
	// corpus the frozen selection must exist inside, and the selector's proposal
	// the plan may widen but never narrow (issue #8474).
	Surface *SurfaceManifest
}

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRoute, fmt.Sprintf(format, args...))
}

// Load reads, decodes and validates one route document.
func Load(path string, m *machine.Machine, options Options) (*Route, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, refuse("%s: %v", path, err)
	}
	data, err := os.ReadFile(absolute)
	if err != nil {
		return nil, refuse("%s: %v", path, err)
	}
	r, err := Parse(data, m, options)
	if err != nil {
		return nil, refuse("%s: %v", path, err)
	}
	r.Path = absolute
	return r, nil
}

// Parse decodes and validates a route document (R1–R10).
func Parse(data []byte, m *machine.Machine, options Options) (*Route, error) {
	if m == nil {
		return nil, refuse("a machine is required")
	}
	// R9 (size half): bounded before decoding so a hostile document cannot
	// allocate its way past the check.
	if len(data) == 0 {
		return nil, refuse("empty document")
	}
	if len(data) > maxBytes {
		return nil, refuse("document is %d bytes; the limit is %d", len(data), maxBytes)
	}
	var r Route
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&r); err != nil {
		return nil, refuse("invalid JSON: %v", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, refuse("trailing content after the document")
	}
	sum := sha256.Sum256(data)
	r.Digest = hex.EncodeToString(sum[:])
	if err := r.validate(m, options); err != nil {
		return nil, err
	}
	// The machine is the authority for resource-control keys; a planner reply
	// cannot invent or change them.
	r.ApplyMachineWorkload(m)
	return &r, nil
}

// States lists the route's states in a stable order.
func (r *Route) States() []string {
	names := make([]string, 0, len(r.Steps))
	for name := range r.Steps {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// StepFor returns the declared step for a state.
func (r *Route) StepFor(state string) (Step, bool) {
	step, ok := r.Steps[state]
	return step, ok
}

// DeclaresEdge reports whether the route acknowledges one edge.
func (r *Route) DeclaresEdge(from, to string) bool {
	for _, edge := range r.Edges {
		if edge == from+"->"+to {
			return true
		}
	}
	return false
}

func (r *Route) validate(m *machine.Machine, options Options) error {
	// R1: version 2; strict decode already refused unknown keys.
	if r.Version != 2 {
		return refuse("R1: version must be 2 (a route is a graph, not a list of steps)")
	}
	// R2: the machine actually loaded.
	if r.Machine.ID != m.ID || r.Machine.Version != m.Version || r.Machine.SHA256 != m.Digest {
		return refuse("R2: route names machine %s v%d sha256:%s; the loaded machine is %s v%d sha256:%s",
			r.Machine.ID, r.Machine.Version, r.Machine.SHA256, m.ID, m.Version, m.Digest)
	}
	// R9 (states half).
	if len(r.Steps) == 0 {
		return refuse("R3: steps must not be empty")
	}
	if len(r.Steps) > maxStates {
		return refuse("R9: %d states; the limit is %d", len(r.Steps), maxStates)
	}
	// R3: the walk starts at the machine's start state, and every named state is
	// a declared one.
	if r.Entry != m.Start {
		return refuse("R3: the walk starts at %q; the machine starts at %q", r.Entry, m.Start)
	}
	for _, name := range r.States() {
		if _, ok := m.States[name]; !ok {
			return refuse("R3: step %q names undeclared state %q", name, name)
		}
	}
	// R4: every state's agent is admitted by that state, defined by the
	// configuration, and is not the special agent.
	for _, name := range r.States() {
		step := r.Steps[name]
		state := m.States[name]
		if !contains(state.Agents, step.Agent) {
			return refuse("R4: state %q names agent %q; the state admits %s",
				name, step.Agent, strings.Join(state.Agents, ", "))
		}
		if len(options.Agents) > 0 && !contains(options.Agents, step.Agent) {
			return refuse("R4: state %q names agent %q, which the configuration does not define", name, step.Agent)
		}
		if options.SpecialAgent != "" && step.Agent == options.SpecialAgent {
			return refuse("R4: state %q names the special agent %q; the planner plans and never executes a step",
				name, options.SpecialAgent)
		}
		if strings.TrimSpace(step.Objective) == "" {
			return refuse("R4: state %q declares no objective", name)
		}
	}
	// R11: a step that declares locks names real keys, and names each one once.
	// The segment's key set is not checked here: which locked step runs first is
	// a property of the walk, not of the declaration, so the runtime holder
	// refuses a legacy later step that names a key outside the set it acquired
	// (internal/lease, ErrWidens). A span walk re-enters through EnsureExpanding.
	for _, name := range r.States() {
		step := r.Steps[name]
		if len(step.Locks) == 0 {
			continue
		}
		seenLock := map[string]bool{}
		for _, key := range step.Locks {
			key = strings.TrimSpace(key)
			if key == "" {
				return refuse("R11: state %q declares an empty lock key", name)
			}
			if seenLock[key] {
				return refuse("R11: state %q declares lock key %q twice", name, key)
			}
			seenLock[key] = true
		}
	}
	// R10: a step names the MCP servers it requires, and every name must be in
	// the subset its agent is permitted. A declaration the configuration cannot
	// check is refused rather than trusted.
	for _, name := range r.States() {
		step := r.Steps[name]
		if len(step.MCP) == 0 {
			continue
		}
		if len(options.MCP) == 0 {
			return refuse("R10: state %q declares MCP servers, and the configuration supplies no permitted sets to check them against", name)
		}
		permitted := options.MCP[step.Agent]
		seen := map[string]bool{}
		for _, server := range step.MCP {
			if strings.TrimSpace(server) == "" {
				return refuse("R10: state %q declares an empty MCP server name", name)
			}
			if seen[server] {
				return refuse("R10: state %q declares MCP server %q twice", name, server)
			}
			seen[server] = true
			if !contains(permitted, server) {
				return refuse("R10: state %q declares MCP server %q, which agent %q is not permitted (%s)",
					name, server, step.Agent, render(permitted))
			}
		}
	}
	// R12: a step that freezes an api-check selection names a real corpus
	// identity, lists no suite that selects nothing, asserts the corpus only
	// when it escalated, carries the selector's digest, and widens rather than
	// narrows the proposal.
	if err := validateStepSpecs(r.Steps, options); err != nil {
		return err
	}
	// R5: a route is the SUBGRAPH this change will traverse, not the whole reachable
	// graph. The machine says which transitions are possible; the plan says which
	// ones it will take, and its shape is the statement — a route with no deployed
	// step has visibly not carried the deploy tail. What remains checkable is that
	// the route invents nothing: every acknowledged edge must be a machine edge
	// between two declared states, named once.
	have := map[string]bool{}
	for _, edge := range r.Edges {
		if !strings.Contains(edge, "->") {
			return refuse("R5: edge %q is not of the form <from>-><to>", edge)
		}
		if have[edge] {
			return refuse("R5: edge %q is acknowledged twice", edge)
		}
		have[edge] = true
		parts := strings.SplitN(edge, "->", 2)
		if !contains(m.States[parts[0]].Targets(), parts[1]) {
			return refuse("R5: the route acknowledges edge %q, which the machine does not declare", edge)
		}
		if _, ok := r.Steps[parts[0]]; !ok {
			return refuse("R5: the route acknowledges edge %q but declares no step for %q", edge, parts[0])
		}
		if _, ok := r.Steps[parts[1]]; !ok {
			return refuse("R5: the route acknowledges edge %q but declares no step for %q", edge, parts[1])
		}
	}
	// R6: the walk must be able to reach a terminal state, and any terminal it
	// names must be a terminal of the machine.
	for _, name := range r.Terminal {
		if !m.IsTerminal(name) {
			return refuse("R6: terminal %q is not a terminal state of the machine (%s)", name, render(m.TerminalStates))
		}
	}
	if err := r.validateNodeLeases(m, options.Leases); err != nil {
		return err
	}
	if !r.reachesTerminal(m) {
		return refuse("R6: no terminal state is reachable from %q through the declared states", r.Entry)
	}
	// R7: every state reachable from entry must declare a step, or the walk can
	// arrive somewhere it has no objective for.
	for _, name := range r.reachable(m) {
		if _, ok := r.Steps[name]; !ok {
			return refuse("R3: state %q is reachable from %q but declares no step", name, r.Entry)
		}
		if !m.IsTerminal(name) && len(m.States[name].Next) == 0 {
			return refuse("R3: reachable state %q declares no edge and is not terminal", name)
		}
	}
	// R8: the prompt is quoted byte for byte. On the planner path the harness
	// supplies it by construction; an external route must supply it itself.
	if options.Prompt != "" && r.Prompt != options.Prompt {
		return refuse("R8: prompt does not quote the operator prompt byte for byte")
	}
	if strings.TrimSpace(r.Rationale) == "" {
		return refuse("rationale must not be empty")
	}
	return nil
}

// reachable lists the states the walk can enter, given the declared steps.
func (r *Route) reachable(m *machine.Machine) []string {
	seen := map[string]bool{}
	queue := []string{r.Entry}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if seen[current] {
			continue
		}
		seen[current] = true
		for _, edge := range m.States[current].Next {
			if _, ok := r.Steps[edge.To]; ok && !seen[edge.To] {
				queue = append(queue, edge.To)
			}
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (r *Route) reachesTerminal(m *machine.Machine) bool {
	visited := map[string]bool{}
	var walk func(string) bool
	walk = func(name string) bool {
		if m.IsTerminal(name) {
			return true
		}
		if visited[name] {
			return false
		}
		visited[name] = true
		for _, edge := range m.States[name].Next {
			if _, ok := r.Steps[edge.To]; !ok {
				continue
			}
			if walk(edge.To) {
				return true
			}
		}
		return false
	}
	return walk(r.Entry)
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func render(values []string) string {
	if len(values) == 0 {
		return "(none)"
	}
	return "[" + strings.Join(values, ", ") + "]"
}
