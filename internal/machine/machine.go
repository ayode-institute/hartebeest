// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package machine reads and validates the declared state machine a route walks.
//
// The machine is the documented edge set: every state names the agents it admits,
// the states it may move to, and the evidence a step in it must produce. A state
// with no exit evidence is refused, because that is an ungated transition; a state
// that cannot reach a terminal state is refused, because that is a dead end; and a
// state nothing reaches from `start` is refused, because it is decoration.
//
// Nothing here knows any particular process. Which states exist, which agents act
// in them and what counts as evidence is the machine document's business; this
// package only proves the document is a machine.
package machine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ErrMachine classifies every document this package refuses.
var ErrMachine = errors.New("machine refused")

// State kinds are declared by membership in the machine's terminalStates and
// holdingStates lists. A work state is every other declared state.
const (
	StateKindWork     = "work"
	StateKindHolding  = "holding"
	StateKindTerminal = "terminal"
)

// maxBytes bounds one machine document so a hostile file cannot exhaust memory.
const maxBytes = 1 << 20

// idPattern keeps state and machine identifiers usable as map keys and in prose.
var idPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

// workloadPattern names a declared workload cgroup profile or concurrency
// limit group. These are opaque keys shared with the server-limits
// configuration; no ordering or prefix meaning is attached to them.
var workloadPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// State is one node: who may act in it, where it leads, and what a step must show.
type State struct {
	Agents []string `json:"agents"`
	Next   []Edge   `json:"next"`
	Exit   []string `json:"exit"`
	// Evidence declares the SHAPE of each exit artifact: evidence name -> field ->
	// JSON type (boolean, string, number, integer, object, array). The exit list says which
	// artifacts must exist; this says what they must contain. Without it a step can
	// answer with the right name and the wrong type and the failure only surfaces at
	// routing, one state later and after the expensive work (#8426: `"opened":
	// "true"` — a string where the guard requires the boolean — stopped a route
	// after its BVT and both infrastructure checks had passed).
	Evidence map[string]map[string]string `json:"evidence,omitempty"`
	// OnExit names the state-transition hook that may run when this state's node
	// answers. Absent means the built-in reply validator; `"none"` disables the seam
	// for this state and says so, rather than leaving it to an empty value.
	OnExit string `json:"onExit,omitempty"`
	// Convergence declares a progress signature for a reviewing state. If the
	// same finding identity appears in `after` consecutive reviews, the router
	// takes Route instead of the edge the current verdict selected. It is a
	// declared property of the machine, not a client-name convention: the
	// evidence item, the findings member and the identity members are named here.
	Convergence *Convergence `json:"convergence,omitempty"`
	// WorkloadCGroup names the cgroup resource profile configured for this
	// state's launches. The value is an opaque profile key looked up in the
	// server-limits configuration; no state-name convention is consulted.
	WorkloadCGroup string `json:"workloadCGroup,omitempty"`
	// ConcurrencyLimitGroup names the concurrency-cap group this state's active
	// launches count against. The value is an opaque group key looked up in the
	// server-limits configuration.
	ConcurrencyLimitGroup string `json:"concurrencyLimitGroup,omitempty"`
	// MayAdvanceHead declares that a completed visit of this state may change
	// the worktree HEAD. The runtime observes HEAD around every visit when
	// preflight is active, refuses an undeclared change, and records the exact
	// before/after commits in the journal so a resume can refresh preparation
	// to that evidenced head without treating it as drift.
	MayAdvanceHead bool `json:"mayAdvanceHead,omitempty"`
	// ToolTimeout is the per-state execution budget for one open tool call
	// (Go duration syntax, e.g. "45m"). It overrides the runtime default and is
	// written into the semantic progress record so a legitimate long suite can be
	// permitted explicitly without allowing a wedged call to run indefinitely.
	ToolTimeout string `json:"toolTimeout,omitempty"`
}

// Convergence is one state's repeated-finding guard. Findings names the member
// of the evidence artifact that holds the array. A finding's identity is either
// the single finding member named by ID or the ordered tuple of members named
// by Fingerprint; exactly one of the two is declared. After is the number of
// consecutive reviews the identity must appear in, including the current one;
// Route is the state entered instead of the verdict's edge when it does.
type Convergence struct {
	Evidence    string   `json:"evidence"`
	Findings    string   `json:"findings"`
	ID          string   `json:"id,omitempty"`
	Fingerprint []string `json:"fingerprint,omitempty"`
	After       int      `json:"after"`
	Route       string   `json:"route"`
}

// Budget bounds completed visits to one declared state. TargetStep names the
// state whose accepted exit evidence is counted; Limit is the maximum number of
// completed visits allowed. The client's machine declares the policy and the
// router enforces it through a "budget:<id>" requirement.
type Budget struct {
	TargetStep  string `json:"targetStep"`
	Limit       int    `json:"limit"`
	Description string `json:"description,omitempty"`
	Waivable    bool   `json:"waivable,omitempty"`
}

// Guard is one machine-owned condition over the exit evidence a state produced.
// A guard names an evidence item, a dotted field inside that item's artifact
// document, and the value(s) the field must hold for the edge to fire.
type Guard struct {
	Evidence string            `json:"evidence"`
	Field    string            `json:"field"`
	Equals   json.RawMessage   `json:"equals,omitempty"`
	In       []json.RawMessage `json:"in,omitempty"`
}

// Requirement is one precondition of the state being entered. Condition names
// where the agent declares it, so an edge cannot invent a precondition; Check
// names the probe that decides it. A judgement precondition has no probe: the
// entering instance reports it, and the router never guesses.
type Requirement struct {
	Condition string `json:"condition"`
	Check     string `json:"check"`
	// The fields below are used only by the generic "evidence" check. They
	// declare an assertion over an evidence document already in the run
	// history: a dotted field path (optionally over every element of an array
	// field) must equal a JSON literal, another evidence field, or the current
	// worktree HEAD. This keeps a client-specific evidence contract declarative
	// in its machine instead of hardcoded in the runtime.
	Evidence        string          `json:"evidence,omitempty"`
	Field           string          `json:"field,omitempty"`
	ArrayField      string          `json:"arrayField,omitempty"`
	Equals          json.RawMessage `json:"equals,omitempty"`
	MatchesEvidence string          `json:"matchesEvidence,omitempty"`
	MatchesField    string          `json:"matchesField,omitempty"`
	MatchesHead     bool            `json:"matchesHead,omitempty"`
}

// SuspendReasonDependency is the closed suspension reason a machine-declared
// suspending edge may emit. It parks the route in the current state until the
// named dependency reaches its wake condition.
const SuspendReasonDependency = "dependency"

// Suspend is the in-place suspension an edge declares instead of a transition.
// The edge's destination is its own state; when the guards match, execution
// stops in that state with this suspension and does not record a completed
// visit. Evidence names the artifact document, and the remaining fields are
// dotted field paths inside it.
type Suspend struct {
	Reason    string `json:"reason"`
	Evidence  string `json:"evidence"`
	DependsOn string `json:"dependsOn"`
	WakeWhen  string `json:"wakeWhen"`
	Finding   string `json:"finding,omitempty"`
}

// Edge is one declared transition: where it goes, when it may fire, and what
// the target state requires. A bare state name is an unconditional edge. An
// edge carrying Suspend stays in its source state and parks the route instead
// of transitioning.
type Edge struct {
	To       string        `json:"to"`
	When     []Guard       `json:"when,omitempty"`
	Requires []Requirement `json:"requires,omitempty"`
	Suspend  *Suspend      `json:"suspend,omitempty"`
}

// guarded reports whether the edge carries any condition at all.
func (e Edge) guarded() bool { return len(e.When) > 0 }

// UnmarshalJSON accepts either a bare state name (an unconditional edge) or the
// full edge object, so a machine that declares no branches stays terse.
func (e *Edge) UnmarshalJSON(data []byte) error {
	var name string
	if err := json.Unmarshal(data, &name); err == nil {
		*e = Edge{To: name}
		return nil
	}
	type plain Edge
	var decoded plain
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		return err
	}
	*e = Edge(decoded)
	return nil
}

// Machine is a declared state machine.
type Machine struct {
	Version        int               `json:"version"`
	ID             string            `json:"id"`
	Start          string            `json:"start"`
	States         map[string]State  `json:"states"`
	Budgets        map[string]Budget `json:"budgets,omitempty"`
	TerminalStates []string          `json:"terminalStates"`
	HoldingStates  []string          `json:"holdingStates,omitempty"`
	MaxVisits      int               `json:"maxVisits"`
	// RequireHandoff makes every non-terminal step owe the phase its evidence
	// routes to a brief. A machine whose steps have nothing to hand on leaves it
	// unset; this repository's delivery process sets it, so a phase cannot leave
	// its successor to rediscover what it established.
	RequireHandoff bool `json:"requireHandoff,omitempty"`
	// OnExhausted names the holding state a walk enters when a state has used up
	// maxVisits. A bounded loop that cannot end has not achieved the goal, so it
	// escalates to a holding decision rather than closing the route.
	OnExhausted string `json:"onExhausted,omitempty"`

	// Path and Digest describe the bytes this machine was read from. The digest is
	// the SHA-256 of those exact bytes, so a route that names a digest names a
	// document, never "whatever the file says today".
	Path   string `json:"-"`
	Digest string `json:"-"`
}

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrMachine, fmt.Sprintf(format, args...))
}

// Load reads, decodes and validates one machine document.
func Load(path string) (*Machine, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, refuse("%s: %v", path, err)
	}
	data, err := os.ReadFile(absolute)
	if err != nil {
		return nil, refuse("%s: %v", path, err)
	}
	m, err := Parse(data)
	if err != nil {
		return nil, refuse("%s: %v", path, err)
	}
	m.Path = absolute
	return m, nil
}

// Parse decodes and validates a machine document, retaining nothing it did not accept.
func Parse(data []byte) (*Machine, error) {
	if len(data) == 0 {
		return nil, refuse("empty document")
	}
	if len(data) > maxBytes {
		return nil, refuse("document is %d bytes; the limit is %d", len(data), maxBytes)
	}
	var m Machine
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&m); err != nil {
		return nil, refuse("invalid JSON: %v", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, refuse("trailing content after the document")
	}
	sum := sha256.Sum256(data)
	m.Digest = hex.EncodeToString(sum[:])
	if err := m.validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

func (m *Machine) validate() error {
	if m.Version != 2 {
		return refuse("version must be 2")
	}
	if !idPattern.MatchString(m.ID) {
		return refuse("id %q must match %s", m.ID, idPattern)
	}
	if len(m.States) == 0 {
		return refuse("states must not be empty")
	}
	if _, ok := m.States[m.Start]; !ok {
		return refuse("start %q is not a declared state", m.Start)
	}
	if m.MaxVisits < 1 {
		return refuse("maxVisits must be at least 1")
	}
	if len(m.TerminalStates) == 0 {
		return refuse("terminalStates must name at least one state")
	}
	terminal := map[string]bool{}
	for _, name := range m.TerminalStates {
		if _, ok := m.States[name]; !ok {
			return refuse("terminal state %q is not a declared state", name)
		}
		if terminal[name] {
			return refuse("terminal state %q is declared twice", name)
		}
		terminal[name] = true
	}
	holding := map[string]bool{}
	for _, name := range m.HoldingStates {
		if _, ok := m.States[name]; !ok {
			return refuse("holding state %q is not a declared state", name)
		}
		if holding[name] {
			return refuse("holding state %q is declared twice", name)
		}
		if terminal[name] {
			return refuse("state %q cannot be both holding and terminal", name)
		}
		holding[name] = true
	}
	if m.OnExhausted != "" && !holding[m.OnExhausted] {
		return refuse("onExhausted %q must name a declared holding state", m.OnExhausted)
	}
	for name, state := range m.States {
		if err := validateState(name, state, m.States, terminal); err != nil {
			return err
		}
	}
	if err := m.validateEvidenceRequirements(); err != nil {
		return err
	}
	if err := m.validateBudgets(); err != nil {
		return err
	}
	if err := m.reachableFromStart(); err != nil {
		return err
	}
	return m.reachesTerminal()
}

// validateEvidenceRequirements ensures every evidence name an "evidence"
// requirement inspects is declared as exit evidence by some state: a typo would
// otherwise refuse every route only at run time.
func (m *Machine) validateEvidenceRequirements() error {
	declared := map[string]bool{}
	for _, state := range m.States {
		for _, name := range state.Exit {
			declared[name] = true
		}
	}
	names := make([]string, 0, len(m.States))
	for name := range m.States {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		state := m.States[name]
		for _, edge := range state.Next {
			for requirementIndex, requirement := range edge.Requires {
				if requirement.Check != "evidence" {
					continue
				}
				where := fmt.Sprintf("state %q edge -> %q requirement %d", name, edge.To, requirementIndex+1)
				if !declared[requirement.Evidence] {
					return refuse("%s inspects evidence %q, which no state declares in exit", where, requirement.Evidence)
				}
				if requirement.MatchesEvidence != "" && !declared[requirement.MatchesEvidence] {
					return refuse("%s compares against evidence %q, which no state declares in exit", where, requirement.MatchesEvidence)
				}
			}
			if edge.Suspend != nil {
				if !declared[edge.Suspend.Evidence] {
					return refuse("state %q suspending edge reads evidence %q, which no state declares in exit", name, edge.Suspend.Evidence)
				}
				for _, guard := range edge.When {
					if !declared[guard.Evidence] {
						return refuse("state %q suspending edge guard reads evidence %q, which no state declares in exit", name, guard.Evidence)
					}
				}
			}
		}
	}
	return nil
}

// validateBudgets checks the client-declared step budgets and every
// "budget:<id>" requirement that names one.
func (m *Machine) validateBudgets() error {
	for id, budget := range m.Budgets {
		if !idPattern.MatchString(id) {
			return refuse("budget %q must match %s", id, idPattern)
		}
		if strings.TrimSpace(budget.TargetStep) == "" {
			return refuse("budget %q names no targetStep", id)
		}
		target, ok := m.States[budget.TargetStep]
		if !ok {
			return refuse("budget %q targetStep %q is not a declared state", id, budget.TargetStep)
		}
		if budget.Limit < 1 {
			return refuse("budget %q limit must be at least 1", id)
		}
		// A budget counts accepted evidence, so its target state's exit evidence
		// must identify that state alone; shared evidence would count another
		// state's completions as this budget's visits.
		for otherName, other := range m.States {
			if otherName == budget.TargetStep {
				continue
			}
			for _, evidence := range target.Exit {
				if containsString(other.Exit, evidence) {
					return refuse("budget %q targetStep %q shares exit evidence %q with state %q; counting would be ambiguous",
						id, budget.TargetStep, evidence, otherName)
				}
			}
		}
	}
	for name, state := range m.States {
		for _, edge := range state.Next {
			for index, requirement := range edge.Requires {
				if !strings.HasPrefix(requirement.Check, "budget:") {
					continue
				}
				id := strings.TrimPrefix(requirement.Check, "budget:")
				if id == "" {
					return refuse("state %q edge -> %q requirement %d names an empty budget reference", name, edge.To, index+1)
				}
				if _, ok := m.Budgets[id]; !ok {
					return refuse("state %q edge -> %q requirement %d names undeclared budget %q", name, edge.To, index+1, id)
				}
			}
		}
	}
	return nil
}

// evidenceTypes is closed: a declared field type must be one the validator can
// check, so a typo in the machine refuses rather than silently skipping.
var evidenceTypes = map[string]bool{"boolean": true, "string": true, "number": true, "integer": true, "object": true, "array": true}

func validateEvidenceShape(name string, state State) error {
	declared := map[string]bool{}
	for _, item := range state.Exit {
		declared[item] = true
	}
	for evidence, fields := range state.Evidence {
		if !declared[evidence] {
			return refuse("state %q declares a shape for evidence %q, which its exit list does not require", name, evidence)
		}
		if len(fields) == 0 {
			return refuse("state %q evidence %q declares no fields", name, evidence)
		}
		for field, kind := range fields {
			if !evidenceTypes[kind] {
				return refuse("state %q evidence %q field %q declares type %q; allowed: array, boolean, integer, number, object, string", name, evidence, field, kind)
			}
		}
	}
	return nil
}

func validateState(name string, state State, states map[string]State, terminal map[string]bool) error {
	if !idPattern.MatchString(name) {
		if err := validateEvidenceShape(name, state); err != nil {
			return err
		}

		return refuse("state %q must match %s", name, idPattern)
	}
	if state.WorkloadCGroup != "" && !workloadPattern.MatchString(state.WorkloadCGroup) {
		return refuse("state %q workloadCGroup %q must match %s", name, state.WorkloadCGroup, workloadPattern)
	}
	if state.ConcurrencyLimitGroup != "" && !workloadPattern.MatchString(state.ConcurrencyLimitGroup) {
		return refuse("state %q concurrencyLimitGroup %q must match %s", name, state.ConcurrencyLimitGroup, workloadPattern)
	}
	if state.ToolTimeout != "" {
		duration, err := time.ParseDuration(state.ToolTimeout)
		if err != nil || duration <= 0 {
			return refuse("state %q toolTimeout %q must be a positive Go duration", name, state.ToolTimeout)
		}
	}
	if len(state.Agents) == 0 {
		return refuse("state %q admits no agent", name)
	}
	if seen := duplicates(state.Agents); len(seen) > 0 {
		return refuse("state %q repeats agent(s) %s", name, strings.Join(seen, ", "))
	}
	if len(state.Exit) == 0 {
		return refuse("state %q declares no exit evidence; an ungated transition is not allowed", name)
	}
	if seen := duplicates(state.Exit); len(seen) > 0 {
		return refuse("state %q repeats evidence %s", name, strings.Join(seen, ", "))
	}
	if state.Convergence != nil {
		policy := state.Convergence
		if policy.Evidence == "" || !containsString(state.Exit, policy.Evidence) {
			return refuse("state %q convergence names evidence %q that the state does not produce", name, policy.Evidence)
		}
		if policy.Findings == "" {
			return refuse("state %q convergence must name the findings member", name)
		}
		if (policy.ID == "") == (len(policy.Fingerprint) == 0) {
			return refuse("state %q convergence must name exactly one finding identity: the id member or the fingerprint member list", name)
		}
		if len(policy.Fingerprint) > 0 {
			seen := map[string]bool{}
			for _, member := range policy.Fingerprint {
				if strings.TrimSpace(member) == "" {
					return refuse("state %q convergence fingerprint must not name an empty member", name)
				}
				if member != strings.TrimSpace(member) {
					return refuse("state %q convergence fingerprint member %q has surrounding whitespace", name, member)
				}
				if seen[member] {
					return refuse("state %q convergence fingerprint repeats member %q", name, member)
				}
				seen[member] = true
			}
		}
		if policy.After < 2 {
			return refuse("state %q convergence after must be at least 2", name)
		}
		if _, ok := states[policy.Route]; !ok {
			return refuse("state %q convergence routes to undeclared state %q", name, policy.Route)
		}
		if policy.Route == name {
			return refuse("state %q convergence routes to itself", name)
		}
	}
	if terminal[name] {
		if len(state.Next) > 0 {
			return refuse("terminal state %q declares transitions %s", name, strings.Join(targets(state.Next), ", "))
		}
		return nil
	}
	if len(state.Next) == 0 {
		return refuse("non-terminal state %q declares no transition", name)
	}
	seenTarget := map[string]bool{}
	guarded := 0
	for _, edge := range state.Next {
		if edge.Suspend != nil {
			if edge.To != name {
				return refuse("state %q suspending edge must target its own state %q, got %q", name, name, edge.To)
			}
			if len(edge.When) == 0 {
				return refuse("state %q suspending edge must be guarded by evidence", name)
			}
			if len(edge.Requires) > 0 {
				return refuse("state %q suspending edge declares entry requirements; a suspension has no entry state", name)
			}
		}
		if _, ok := states[edge.To]; !ok {
			return refuse("state %q moves to undeclared state %q", name, edge.To)
		}
		if seenTarget[edge.To] {
			return refuse("state %q declares two edges to %q; the router could not choose between them", name, edge.To)
		}
		seenTarget[edge.To] = true
		if edge.guarded() {
			guarded++
		}
		if err := validateEdge(name, edge); err != nil {
			return err
		}
	}
	// A mixed state is unroutable: an unconditional edge always fires, so every
	// guarded edge beside it could never be selected, and the branch would be
	// decoration. A state either branches on evidence or walks a single edge.
	if guarded != 0 && guarded != len(state.Next) {
		return refuse("state %q mixes %d guarded and %d unguarded edges; a state branches on evidence or not at all",
			name, guarded, len(state.Next)-guarded)
	}
	return nil
}

func validateEdge(name string, edge Edge) error {
	for index, guard := range edge.When {
		where := fmt.Sprintf("state %q edge -> %q guard %d", name, edge.To, index+1)
		if guard.Evidence == "" {
			return refuse("%s names no evidence", where)
		}
		if guard.Field == "" {
			return refuse("%s names no field", where)
		}
		if len(guard.Equals) > 0 && len(guard.In) > 0 {
			return refuse("%s declares both equals and in; one comparison per guard", where)
		}
		if len(guard.Equals) == 0 && len(guard.In) == 0 {
			return refuse("%s declares neither equals nor in", where)
		}
	}
	for index, requirement := range edge.Requires {
		where := fmt.Sprintf("state %q edge -> %q requirement %d", name, edge.To, index+1)
		if requirement.Condition == "" {
			return refuse("%s names no condition", where)
		}
		if requirement.Check == "" {
			return refuse("%s names no check", where)
		}
		if err := validateRequirement(where, requirement); err != nil {
			return err
		}
	}
	if edge.Suspend != nil {
		where := fmt.Sprintf("state %q suspending edge", name)
		spec := edge.Suspend
		if spec.Reason != SuspendReasonDependency {
			return refuse("%s reason %q must be %q", where, spec.Reason, SuspendReasonDependency)
		}
		if strings.TrimSpace(spec.Evidence) == "" || spec.Evidence != strings.TrimSpace(spec.Evidence) {
			return refuse("%s names no evidence document", where)
		}
		if strings.TrimSpace(spec.DependsOn) == "" || spec.DependsOn != strings.TrimSpace(spec.DependsOn) {
			return refuse("%s names no dependsOn field", where)
		}
		if strings.TrimSpace(spec.WakeWhen) == "" || spec.WakeWhen != strings.TrimSpace(spec.WakeWhen) {
			return refuse("%s names no wakeWhen field", where)
		}
		if spec.Finding != "" && spec.Finding != strings.TrimSpace(spec.Finding) {
			return refuse("%s finding field has surrounding whitespace", where)
		}
	}
	return nil
}

func validateRequirement(where string, requirement Requirement) error {
	hasEvidenceFields := requirement.Evidence != "" || requirement.Field != "" ||
		requirement.ArrayField != "" || len(requirement.Equals) > 0 ||
		requirement.MatchesEvidence != "" || requirement.MatchesField != "" || requirement.MatchesHead
	if requirement.Check != "evidence" {
		if hasEvidenceFields {
			return refuse("%s declares evidence assertion fields with check %q; those fields belong only to check \"evidence\"", where, requirement.Check)
		}
		return nil
	}
	if strings.TrimSpace(requirement.Evidence) == "" {
		return refuse("%s check \"evidence\" names no evidence", where)
	}
	if strings.TrimSpace(requirement.Field) == "" {
		return refuse("%s check \"evidence\" names no field", where)
	}
	if strings.TrimSpace(requirement.ArrayField) != requirement.ArrayField {
		return refuse("%s arrayField must not have surrounding whitespace", where)
	}
	modes := 0
	if len(requirement.Equals) > 0 {
		modes++
		if !json.Valid(requirement.Equals) {
			return refuse("%s equals is not valid JSON", where)
		}
	}
	if requirement.MatchesEvidence != "" || requirement.MatchesField != "" {
		modes++
		if strings.TrimSpace(requirement.MatchesEvidence) == "" || strings.TrimSpace(requirement.MatchesField) == "" {
			return refuse("%s matchesEvidence and matchesField must be declared together", where)
		}
		if requirement.ArrayField != "" {
			return refuse("%s cannot combine arrayField with matchesEvidence", where)
		}
	}
	if requirement.MatchesHead {
		modes++
		if requirement.ArrayField != "" {
			return refuse("%s cannot combine arrayField with matchesHead", where)
		}
	}
	if modes != 1 {
		return refuse("%s check \"evidence\" must declare exactly one of equals, matchesEvidence/matchesField, or matchesHead", where)
	}
	return nil
}

// targets lists an edge set's destinations, for messages.
func targets(edges []Edge) []string {
	names := make([]string, 0, len(edges))
	for _, edge := range edges {
		names = append(names, edge.To)
	}
	return names
}

// reachableFromStart refuses a state nothing can enter: an unreachable state is a
// claim about the process that no step can ever satisfy.
func (m *Machine) reachableFromStart() error {
	seen := map[string]bool{m.Start: true}
	queue := []string{m.Start}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for _, edge := range m.States[current].Next {
			if !seen[edge.To] {
				seen[edge.To] = true
				queue = append(queue, edge.To)
			}
		}
	}
	var unreachable []string
	for name := range m.States {
		if !seen[name] {
			unreachable = append(unreachable, name)
		}
	}
	if len(unreachable) > 0 {
		sort.Strings(unreachable)
		return refuse("state(s) unreachable from %q: %s", m.Start, strings.Join(unreachable, ", "))
	}
	return nil
}

// reachesTerminal refuses a state that cannot end: a route that enters it could
// never complete, and no amount of evidence would make it complete. This is a
// least fixed point, not a depth-first walk: a state in a cycle that also has a
// path out to a terminal still reaches it, and a cycle is not itself a dead end.
func (m *Machine) reachesTerminal() error {
	reaches := map[string]bool{}
	for _, name := range m.TerminalStates {
		reaches[name] = true
	}
	for changed := true; changed; {
		changed = false
		for name, state := range m.States {
			if reaches[name] {
				continue
			}
			for _, edge := range state.Next {
				if reaches[edge.To] {
					reaches[name] = true
					changed = true
					break
				}
			}
		}
	}
	var dead []string
	for name := range m.States {
		if !reaches[name] {
			dead = append(dead, name)
		}
	}
	if len(dead) > 0 {
		sort.Strings(dead)
		return refuse("state(s) cannot reach a terminal state: %s", strings.Join(dead, ", "))
	}
	return nil
}

// Targets lists the states this state may move to.
func (s State) Targets() []string { return targets(s.Next) }

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// IsTerminal reports whether a state ends a walk.
func (m *Machine) IsTerminal(name string) bool {
	for _, terminal := range m.TerminalStates {
		if terminal == name {
			return true
		}
	}
	return false
}

// IsHolding reports whether a state is one of the declared holding states.
func (m *Machine) IsHolding(name string) bool {
	for _, holding := range m.HoldingStates {
		if holding == name {
			return true
		}
	}
	return false
}

// StateKind is the declared role of one state: work, holding or terminal.
func (m *Machine) StateKind(name string) (string, error) {
	if _, ok := m.States[name]; !ok {
		return "", refuse("state %q is not declared", name)
	}
	switch {
	case m.IsTerminal(name):
		return StateKindTerminal, nil
	case m.IsHolding(name):
		return StateKindHolding, nil
	default:
		return StateKindWork, nil
	}
}

// WorkloadCGroup returns one state's declared cgroup profile key, or empty.
func (m *Machine) WorkloadCGroup(name string) string {
	return m.States[name].WorkloadCGroup
}

// ConcurrencyLimitGroup returns one state's declared concurrency limit group
// key, or empty.
func (m *Machine) ConcurrencyLimitGroup(name string) string {
	return m.States[name].ConcurrencyLimitGroup
}

// HasWorkloadDeclarations reports whether any state declares a workload cgroup
// profile or concurrency limit group.
func (m *Machine) HasWorkloadDeclarations() bool {
	for _, state := range m.States {
		if state.WorkloadCGroup != "" || state.ConcurrencyLimitGroup != "" {
			return true
		}
	}
	return false
}

// Edge returns the declared edge from one state to another, if the machine has one.
func (m *Machine) Edge(from, to string) (Edge, bool) {
	state, ok := m.States[from]
	if !ok {
		return Edge{}, false
	}
	for _, edge := range state.Next {
		if edge.To == to {
			return edge, true
		}
	}
	return Edge{}, false
}

func duplicates(values []string) []string {
	seen := map[string]bool{}
	var repeated []string
	for _, value := range values {
		if seen[value] {
			repeated = append(repeated, value)
			continue
		}
		seen[value] = true
	}
	sort.Strings(repeated)
	return repeated
}
