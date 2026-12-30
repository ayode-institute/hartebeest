// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package route

import (
	"fmt"
	"strings"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

// NodeLease is one lease SPAN declared by the plan. It is anchored on states, not
// on agents: a state is a node of the machine and its name is unique, while one
// agent may run several states.
//
//	{fromNode: "implemented", throughNode: "pull-request", leases: ["build:global"]}
//	{atNode: "merged", leases: ["merge:development"]}
//
// The keys are held from the entry of fromNode until the walk definitively
// leaves the span: by default a transition to a state from which throughNode is
// no longer reachable. A loop that returns to fromNode keeps the span open, so
// every pass is protected; leaving it closes the epoch, and a later entry to
// fromNode starts a new one. atNode is the degenerate span active only at that
// state: it closes on the next transition, so a later re-entry starts a new
// epoch.
//
// A from..through span may additionally declare ExitWhen with OutsideStates, an
// explicit allow-list of the states in which the span remains open. Entering any
// other state closes the epoch immediately, even when throughNode is still
// theoretically reachable through a rework loop; the span reopens only on a fresh
// entry to fromNode. Both endpoints must be in OutsideStates. When ExitWhen is
// omitted the span keeps the default terminus-reachability policy.
//
// A span is a POLICY, not an inference: a plan may deliberately cover a node that
// does not touch the resource, and only an explicit span can say so.
type NodeLease struct {
	// ID is an optional stable span identifier used by a later span's reuse
	// selector. When omitted, SpanID derives a stable identity from the span's
	// index and anchors.
	ID          string   `json:"id,omitempty"`
	FromNode    string   `json:"fromNode,omitempty"`
	ThroughNode string   `json:"throughNode,omitempty"`
	AtNode      string   `json:"atNode,omitempty"`
	Leases      []string `json:"leases,omitempty"`
	// Choice references a route-level LeaseChoiceSet. The span requires one of
	// that set's options' complete key sets rather than fixed Leases.
	Choice string `json:"choice,omitempty"`
	// Option restricts a choice span to one named option of its choice set.
	Option string `json:"option,omitempty"`
	// Reuse names an earlier choice span whose selected option this span shares.
	Reuse string `json:"reuse,omitempty"`
	// ExitWhen optionally narrows when a fromNode..throughNode span closes.
	// OutsideStates is an explicit allow-list of states in which the span stays
	// open; entering any other state closes the epoch even if throughNode remains
	// reachable. Omitted means the historical terminus-reachability policy.
	ExitWhen *NodeLeaseExitWhen `json:"exitWhen,omitempty"`
}

// NodeLeaseExitWhen is the optional explicit exit policy for one span.
type NodeLeaseExitWhen struct {
	// OutsideStates names every state in which the span may remain open. Entering
	// a state absent from this list closes the span for the epoch. The list must
	// name both endpoints of the span and only states the route declares.
	OutsideStates []string `json:"outsideStates,omitempty"`
}

// LeaseChoiceOption is one named option of a LeaseChoiceSet: a complete,
// non-empty lease key set.
type LeaseChoiceOption struct {
	Name   string   `json:"name"`
	Leases []string `json:"leases"`
}

// LeaseChoiceSet is a named N-way choice among complete lease key sets.
type LeaseChoiceSet struct {
	Name    string              `json:"name"`
	Options []LeaseChoiceOption `json:"options"`
}

// ends returns the span's first and last state.
func (n NodeLease) ends() (string, string) {
	if n.AtNode != "" {
		return n.AtNode, n.AtNode
	}
	return n.FromNode, n.ThroughNode
}

// exitAllowed reports whether a from..through span may remain open in state.
// Without ExitWhen every state is allowed and the default terminus-reachability
// rule decides closure.
func (n NodeLease) exitAllowed(state string) bool {
	if n.ExitWhen == nil {
		return true
	}
	for _, candidate := range n.ExitWhen.OutsideStates {
		if strings.TrimSpace(candidate) == state {
			return true
		}
	}
	return false
}

// SpanState is the lifecycle of one span at the walk's current state.
//
// A span is open from the entry of fromNode until a transition lands on a state
// from which throughNode is no longer reachable. It is then closed for that
// epoch. Entering fromNode again starts a new epoch: the walk can leave a span
// and later re-enter it, and that re-entry needs a fresh lease acquisition (or
// an expansion of the lease the run already holds for other spans).
type SpanState int

const (
	// SpanUnopened is a span whose start has not been entered yet.
	SpanUnopened SpanState = iota
	// SpanOpen is a span the walk is currently inside.
	SpanOpen
	// SpanClosed is a span that has been definitively exited, or whose start
	// became unreachable before it opened. It is not openable for this epoch.
	SpanClosed
)

// AdvanceSpans records that the walk entered state now, updating each span.
//
// A span opens on entry to its start. A fromNode..throughNode span stays open
// while the current state can still reach its end, so a traversal that leaves
// the end for the start of the same loop keeps the lease. An atNode span is
// active only at that exact state: the next transition closes it, even when the
// route can loop back later, because the state that needed the resource is no
// longer running. Both kinds close when the current state can no longer reach
// the end, and a closed span opens again only on a fresh entry to its start.
func (r *Route) AdvanceSpans(states []SpanState, now string) {
	if len(states) != len(r.NodeLeases) {
		return
	}
	for index, span := range r.NodeLeases {
		from, through := span.ends()
		switch states[index] {
		case SpanUnopened:
			if now == from {
				if span.exitAllowed(now) {
					states[index] = SpanOpen
				} else {
					states[index] = SpanClosed
				}
			} else if !r.reaches(now, from) {
				states[index] = SpanClosed
			}
		case SpanOpen:
			if from == through {
				if now != from {
					states[index] = SpanClosed
				}
			} else if !span.exitAllowed(now) || !r.reaches(now, through) {
				states[index] = SpanClosed
			}
		case SpanClosed:
			if now == from && span.exitAllowed(now) {
				states[index] = SpanOpen
			}
		}
	}
}

// NodeLeaseKeys is the fixed key set a step must hold: the fixed-lease spans
// that are open at the current state. It does not include choice-span keys;
// option-aware callers use the candidate option sets.
func (r *Route) NodeLeaseKeys(states []SpanState) []string {
	seen := map[string]bool{}
	var keys []string
	for index, span := range r.NodeLeases {
		if index >= len(states) || states[index] != SpanOpen || span.Choice != "" {
			continue
		}
		for _, key := range span.Leases {
			key = strings.TrimSpace(key)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			keys = append(keys, key)
		}
	}
	return keys
}

// LeaseChoiceSet returns the named choice set.
func (r *Route) LeaseChoiceSet(name string) (LeaseChoiceSet, bool) {
	name = strings.TrimSpace(name)
	for _, set := range r.LeaseChoices {
		if strings.TrimSpace(set.Name) == name {
			return set, true
		}
	}
	return LeaseChoiceSet{}, false
}

// ChoiceOption returns the named option of a choice set.
func (r *Route) ChoiceOption(choice, option string) (LeaseChoiceOption, bool) {
	set, ok := r.LeaseChoiceSet(choice)
	if !ok {
		return LeaseChoiceOption{}, false
	}
	option = strings.TrimSpace(option)
	for _, candidate := range set.Options {
		if strings.TrimSpace(candidate.Name) == option {
			return candidate, true
		}
	}
	return LeaseChoiceOption{}, false
}

// ChoiceOptionKeys returns the trimmed keys of one option.
func (r *Route) ChoiceOptionKeys(choice, option string) []string {
	chosen, ok := r.ChoiceOption(choice, option)
	if !ok {
		return nil
	}
	return trimmedKeys(chosen.Leases)
}

// SpanID is a span's stable identity for persistence and reuse selectors.
func (r *Route) SpanID(index int) string {
	if index < 0 || index >= len(r.NodeLeases) {
		return ""
	}
	span := r.NodeLeases[index]
	if id := strings.TrimSpace(span.ID); id != "" {
		return id
	}
	from, through := span.ends()
	if from == through {
		return fmt.Sprintf("#%d:at:%s", index, from)
	}
	return fmt.Sprintf("#%d:from:%s..to:%s", index, from, through)
}

// SpanLeaseKeys returns the keys for a span under the selected option. A fixed
// span ignores the option; a choice span returns that option's complete key set.
func (r *Route) SpanLeaseKeys(index int, option string) []string {
	if index < 0 || index >= len(r.NodeLeases) {
		return nil
	}
	span := r.NodeLeases[index]
	if span.Choice == "" {
		return trimmedKeys(span.Leases)
	}
	return r.ChoiceOptionKeys(span.Choice, option)
}

// ReuseTargetIndex resolves a span's reuse identifier to an earlier span index,
// or -1 when the span has no reuse selector or the identifier does not match a
// prior span.
func (r *Route) ReuseTargetIndex(index int) int {
	if index < 0 || index >= len(r.NodeLeases) {
		return -1
	}
	reuse := strings.TrimSpace(r.NodeLeases[index].Reuse)
	if reuse == "" {
		return -1
	}
	for prior := 0; prior < index; prior++ {
		if r.SpanID(prior) == reuse || strings.TrimSpace(r.NodeLeases[prior].ID) == reuse {
			return prior
		}
	}
	return -1
}

// SpanChoiceRoot follows reuse selectors to the consuming span whose binding a
// reuse span shares. A non-reuse span is its own root.
func (r *Route) SpanChoiceRoot(index int) int {
	if index < 0 || index >= len(r.NodeLeases) {
		return index
	}
	root := index
	for steps := 0; steps <= len(r.NodeLeases); steps++ {
		span := r.NodeLeases[root]
		if span.Choice == "" || strings.TrimSpace(span.Reuse) == "" {
			return root
		}
		target := r.ReuseTargetIndex(root)
		if target < 0 {
			return root
		}
		root = target
	}
	return root
}

// trimmedKeys trims keys and removes blanks and duplicates while preserving
// declaration order.
func trimmedKeys(raw []string) []string {
	seen := map[string]bool{}
	var keys []string
	for _, value := range raw {
		key := strings.TrimSpace(value)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		keys = append(keys, key)
	}
	return keys
}

// reaches reports whether target is reachable from start along the route's own
// edges.
func (r *Route) reaches(start, target string) bool {
	if start == target {
		return true
	}
	seen := map[string]bool{}
	queue := []string{start}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if seen[current] {
			continue
		}
		seen[current] = true
		for _, edge := range r.Edges {
			parts := strings.SplitN(edge, "->", 2)
			if len(parts) != 2 || parts[0] != current {
				continue
			}
			if parts[1] == target {
				return true
			}
			queue = append(queue, parts[1])
		}
	}
	return false
}

// allowsKey reports whether an allow-list admits a key. An entry ending in `*` is
// a prefix rule, which is how an agent says "any stack key of any stack" without
// the configuration having to enumerate stacks that do not exist yet.
func allowsKey(allowed []string, key string) bool {
	for _, entry := range allowed {
		if entry == key {
			return true
		}
		if strings.HasSuffix(entry, "*") && strings.HasPrefix(key, strings.TrimSuffix(entry, "*")) {
			return true
		}
	}
	return false
}

// validateLeaseChoices checks the route-level choice sets.
func (r *Route) validateLeaseChoices() error {
	seenSets := map[string]int{}
	for index, set := range r.LeaseChoices {
		name := strings.TrimSpace(set.Name)
		if name == "" {
			return refuse("R14: leaseChoices[%d] declares no name", index)
		}
		if _, duplicate := seenSets[name]; duplicate {
			return refuse("R14: leaseChoices declares %q twice", name)
		}
		seenSets[name] = index
		if len(set.Options) == 0 {
			return refuse("R14: leaseChoices %q declares no options", name)
		}
		seenOptions := map[string]bool{}
		for optionIndex, option := range set.Options {
			optionName := strings.TrimSpace(option.Name)
			if optionName == "" {
				return refuse("R14: leaseChoices %q option %d declares no name", name, optionIndex)
			}
			if seenOptions[optionName] {
				return refuse("R14: leaseChoices %q declares option %q twice", name, optionName)
			}
			seenOptions[optionName] = true
			if len(option.Leases) == 0 {
				return refuse("R14: leaseChoices %q option %q declares no leases", name, optionName)
			}
			seenKeys := map[string]bool{}
			for _, raw := range option.Leases {
				key := strings.TrimSpace(raw)
				if key == "" {
					return refuse("R14: leaseChoices %q option %q declares an empty key", name, optionName)
				}
				if seenKeys[key] {
					return refuse("R14: leaseChoices %q option %q declares %q twice", name, optionName, key)
				}
				seenKeys[key] = true
			}
		}
	}
	return nil
}

// validateNodeLeaseExitWhen refuses an exit policy the walk cannot honour.
func validateNodeLeaseExitWhen(index int, span NodeLease, declared map[string]bool) error {
	if span.ExitWhen == nil {
		return nil
	}
	if span.AtNode != "" {
		return refuse("R14: span %d names exitWhen on an atNode span; exitWhen applies only to fromNode..throughNode spans", index)
	}
	from, through := span.ends()
	if len(span.ExitWhen.OutsideStates) == 0 {
		return refuse("R14: span %d exitWhen requires a non-empty outsideStates list", index)
	}
	seen := map[string]bool{}
	for _, raw := range span.ExitWhen.OutsideStates {
		state := strings.TrimSpace(raw)
		if state == "" {
			return refuse("R14: span %d exitWhen declares an empty outsideStates entry", index)
		}
		if seen[state] {
			return refuse("R14: span %d exitWhen declares %q twice in outsideStates", index, state)
		}
		seen[state] = true
		if !declared[state] {
			return refuse("R14: span %d exitWhen names %q, which the route does not declare", index, state)
		}
	}
	if !seen[from] || !seen[through] {
		return refuse("R14: span %d exitWhen outsideStates must include fromNode %q and throughNode %q", index, from, through)
	}
	return nil
}

// validateNodeLeases refuses a span the machine cannot execute and a key the
// configuration does not allow. It knows nothing about what a key means.
func (r *Route) validateNodeLeases(m *machine.Machine, allow map[string][]string) error {
	if err := r.validateLeaseChoices(); err != nil {
		return err
	}
	declared := map[string]bool{}
	for _, name := range r.States() {
		declared[name] = true
	}
	type spanKeys struct {
		from, through string
		key           string
	}
	var held []spanKeys

	// Validate span identifiers are unique and choice references resolve.
	seenIDs := map[string]int{}
	for index := range r.NodeLeases {
		id := r.SpanID(index)
		if prior, duplicate := seenIDs[id]; duplicate {
			return refuse("R14: nodeLeases span %d reuses span id %q of span %d", index, id, prior)
		}
		seenIDs[id] = index
	}
	distinctConsumers := map[string]int{}
	explicitOwner := map[string]map[string]int{}
	for index, span := range r.NodeLeases {
		if span.Choice == "" {
			if span.Option != "" || span.Reuse != "" {
				return refuse("R14: span %d names option or reuse without a choice", index)
			}
			continue
		}
		if span.Leases != nil {
			return refuse("R14: span %d names both leases and choice", index)
		}
		set, exists := r.LeaseChoiceSet(span.Choice)
		if !exists {
			return refuse("R14: span %d references undeclared choice %q", index, span.Choice)
		}
		if span.Reuse != "" {
			if span.Option != "" {
				return refuse("R14: span %d names both option and reuse", index)
			}
			target := r.ReuseTargetIndex(index)
			if target < 0 {
				return refuse("R14: span %d reuses %q, which does not name a prior span", index, span.Reuse)
			}
			if r.NodeLeases[target].Choice == "" {
				return refuse("R14: span %d reuses fixed span %d", index, target)
			}
			if r.NodeLeases[target].Choice != span.Choice {
				return refuse("R14: span %d reuses span %d from choice %q, not %q", index, target, r.NodeLeases[target].Choice, span.Choice)
			}
			continue
		}
		distinctConsumers[strings.TrimSpace(span.Choice)]++
		if span.Option != "" {
			found := false
			for _, option := range set.Options {
				if strings.TrimSpace(option.Name) == strings.TrimSpace(span.Option) {
					found = true
					break
				}
			}
			if !found {
				return refuse("R14: span %d selects option %q, which choice %q does not declare", index, span.Option, span.Choice)
			}
			if explicitOwner[span.Choice] == nil {
				explicitOwner[span.Choice] = map[string]int{}
			}
			if prior, duplicate := explicitOwner[span.Choice][strings.TrimSpace(span.Option)]; duplicate {
				return refuse("R14: choice %q option %q is selected by spans %d and %d", span.Choice, span.Option, prior, index)
			}
			explicitOwner[span.Choice][strings.TrimSpace(span.Option)] = index
		}
	}
	for choice, count := range distinctConsumers {
		set, _ := r.LeaseChoiceSet(choice)
		if count > len(set.Options) {
			return refuse("R14: choice %q has %d distinct-consuming spans but only %d options", choice, count, len(set.Options))
		}
	}

	for index, span := range r.NodeLeases {
		from, through := span.ends()
		if span.AtNode != "" && (span.FromNode != "" || span.ThroughNode != "") {
			return refuse("R14: a span names atNode and fromNode/throughNode together")
		}
		if from == "" || through == "" {
			return refuse("R14: a span must name atNode, or both fromNode and throughNode")
		}
		if !declared[from] {
			return refuse("R14: span starts at %q, which the route does not declare", from)
		}
		if !declared[through] {
			return refuse("R14: span ends at %q, which the route does not declare", through)
		}
		if m.States[from].Agents == nil {
			return refuse("R14: span starts at %q, which the machine does not declare", from)
		}
		if err := validateNodeLeaseExitWhen(index, span, declared); err != nil {
			return err
		}
		if !r.reaches(from, through) {
			return refuse("R14: span %s..%s can never open: %q does not reach %q along the route's edges", from, through, from, through)
		}
		if span.Choice == "" {
			if len(span.Leases) == 0 {
				return refuse("R14: span %s..%s declares no leases", from, through)
			}
			seenKey := map[string]bool{}
			for _, raw := range span.Leases {
				key := strings.TrimSpace(raw)
				if key == "" {
					return refuse("R14: span %s..%s declares an empty key", from, through)
				}
				if seenKey[key] {
					return refuse("R14: span %s..%s declares %q twice", from, through, key)
				}
				seenKey[key] = true
				agent := r.Steps[from].Agent
				if allow != nil && !allowsKey(allow[agent], key) {
					allowed := strings.Join(allow[agent], ", ")
					if allowed == "" {
						allowed = "none"
					}
					return refuse("R14: agent %q may not require %q (allowed: %s)", agent, key, allowed)
				}
				for _, prior := range held {
					if prior.key != key {
						continue
					}
					nested := (prior.from == from && prior.through == through) ||
						(prior.from == from && through <= prior.through) ||
						(prior.from <= from && prior.through == through)
					if !nested && (prior.from == from || prior.through == through) {
						return refuse("R14: key %q is held by overlapping spans %s..%s and %s..%s: a gap would release and re-acquire it mid-walk",
							key, prior.from, prior.through, from, through)
					}
				}
				held = append(held, spanKeys{from: from, through: through, key: key})
			}
			continue
		}
		set, _ := r.LeaseChoiceSet(span.Choice)
		agent := r.Steps[from].Agent
		for _, option := range set.Options {
			optionName := strings.TrimSpace(option.Name)
			for _, raw := range option.Leases {
				key := strings.TrimSpace(raw)
				if allow != nil && !allowsKey(allow[agent], key) {
					allowed := strings.Join(allow[agent], ", ")
					if allowed == "" {
						allowed = "none"
					}
					return refuse("R14: agent %q may not require %q for choice %q option %q (allowed: %s)",
						agent, key, span.Choice, optionName, allowed)
				}
			}
		}
	}

	// Pairwise overlap check across every allowed binding. Two spans that can be
	// open across the same anchor boundary must not require a common key unless
	// one nests inside the other; a gap would release and re-acquire the key.
	type possibleBinding struct {
		option string
		keys   []string
	}
	possible := make([][]possibleBinding, len(r.NodeLeases))
	for index, span := range r.NodeLeases {
		if span.Choice == "" {
			possible[index] = []possibleBinding{{keys: trimmedKeys(span.Leases)}}
			continue
		}
		set, _ := r.LeaseChoiceSet(span.Choice)
		if span.Reuse != "" {
			target := r.SpanChoiceRoot(index)
			possible[index] = possible[target]
			continue
		}
		if span.Option != "" {
			possible[index] = []possibleBinding{{option: strings.TrimSpace(span.Option), keys: r.ChoiceOptionKeys(span.Choice, span.Option)}}
			continue
		}
		for _, option := range set.Options {
			optionName := strings.TrimSpace(option.Name)
			possible[index] = append(possible[index], possibleBinding{
				option: optionName,
				keys:   trimmedKeys(option.Leases),
			})
		}
	}
	for i := 0; i < len(r.NodeLeases); i++ {
		for j := i + 1; j < len(r.NodeLeases); j++ {
			first, second := r.NodeLeases[i], r.NodeLeases[j]
			fromA, throughA := first.ends()
			fromB, throughB := second.ends()
			nested := (fromA == fromB && throughA == throughB) ||
				(fromA == fromB && throughB <= throughA) ||
				(fromA <= fromB && throughA == throughB)
			if nested || (fromA != fromB && throughA != throughB) {
				continue
			}
			rootsDiffer := false
			if first.Choice != "" && second.Choice != "" && first.Choice == second.Choice {
				rootsDiffer = r.SpanChoiceRoot(i) != r.SpanChoiceRoot(j)
			}
			for _, bindingA := range possible[i] {
				for _, bindingB := range possible[j] {
					if rootsDiffer && bindingA.option == bindingB.option {
						continue // distinct-consuming spans bind distinct options
					}
					var shared string
					for _, keyA := range bindingA.keys {
						for _, keyB := range bindingB.keys {
							if keyA == keyB {
								shared = keyA
								break
							}
						}
						if shared != "" {
							break
						}
					}
					if shared != "" {
						return refuse("R14: key %q is held by overlapping spans %s..%s and %s..%s: a gap would release and re-acquire it mid-walk",
							shared, fromA, throughA, fromB, throughB)
					}
				}
			}
		}
	}
	return nil
}

// NodeLeaseUnion is every key any span of this route can require, including every
// option of every referenced choice set. It is a review/audit view, never an
// acquisition set: the executor acquires one complete candidate option set at a
// time and never flattens options of one choice into a single hold.
func (r *Route) NodeLeaseUnion() []string {
	seen := map[string]bool{}
	var keys []string
	add := func(raw []string) {
		for _, value := range raw {
			key := strings.TrimSpace(value)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			keys = append(keys, key)
		}
	}
	for _, span := range r.NodeLeases {
		if span.Choice == "" {
			add(span.Leases)
			continue
		}
		set, ok := r.LeaseChoiceSet(span.Choice)
		if !ok {
			continue
		}
		for _, option := range set.Options {
			add(option.Leases)
		}
	}
	return keys
}
