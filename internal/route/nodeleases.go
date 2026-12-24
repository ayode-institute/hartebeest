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
// leaves the span: a transition to a state from which throughNode is no longer
// reachable. A loop that returns to fromNode keeps the span open, so every pass
// is protected; leaving it closes the epoch, and a later entry to fromNode starts
// a new one. atNode is the degenerate span active only at that state: it closes
// on the next transition, so a later re-entry starts a new epoch.
//
// A span is a POLICY, not an inference: a plan may deliberately cover a node that
// does not touch the resource, and only an explicit span can say so.
type NodeLease struct {
	FromNode    string   `json:"fromNode,omitempty"`
	ThroughNode string   `json:"throughNode,omitempty"`
	AtNode      string   `json:"atNode,omitempty"`
	Leases      []string `json:"leases"`
}

// ends returns the span's first and last state.
func (n NodeLease) ends() (string, string) {
	if n.AtNode != "" {
		return n.AtNode, n.AtNode
	}
	return n.FromNode, n.ThroughNode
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
				states[index] = SpanOpen
			} else if !r.reaches(now, from) {
				states[index] = SpanClosed
			}
		case SpanOpen:
			if from == through {
				if now != from {
					states[index] = SpanClosed
				}
			} else if !r.reaches(now, through) {
				states[index] = SpanClosed
			}
		case SpanClosed:
			if now == from {
				states[index] = SpanOpen
			}
		}
	}
}

// NodeLeaseKeys is the key set a step must hold: the spans that are open at the
// current state.
func (r *Route) NodeLeaseKeys(states []SpanState) []string {
	seen := map[string]bool{}
	var keys []string
	for index, span := range r.NodeLeases {
		if index >= len(states) || states[index] != SpanOpen {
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

// partitionColour parses a lease key ending in "/partition:<flowstate>/<colour>"
// (or the unprefixed form) into the partition identity and its colour.
func partitionColour(key string) (string, string, bool) {
	slash := strings.LastIndex(key, "/")
	if slash <= 0 || slash == len(key)-1 {
		return "", "", false
	}
	base, colour := key[:slash], key[slash+1:]
	segment := base
	if at := strings.LastIndex(base, "/"); at >= 0 {
		segment = base[at+1:]
	}
	if !strings.HasPrefix(segment, "partition:") || len(segment) == len("partition:") {
		return "", "", false
	}
	return base, colour, true
}

// ValidateLeaseKeys refuses a key set that requires two colours of one
// partition simultaneously. A route may hold blue or green for a partition, or
// another colour, but never two at once.
func ValidateLeaseKeys(keys []string) error {
	seen := map[string]string{}
	for _, raw := range keys {
		key := strings.TrimSpace(raw)
		base, colour, ok := partitionColour(key)
		if !ok {
			continue
		}
		if prior, exists := seen[base]; exists && prior != colour {
			return fmt.Errorf("lease keys %q and %q hold two colours (%s and %s) of partition %s simultaneously", colour, prior, colour, prior, base)
		}
		seen[base] = colour
	}
	return nil
}

func isMergeLease(key string) bool {
	key = strings.TrimSpace(key)
	segment := key
	if at := strings.LastIndex(key, "/"); at >= 0 && at < len(key)-1 {
		segment = key[at+1:]
	}
	return strings.HasPrefix(segment, "merge:")
}

// validateNodeLeases refuses a span the machine cannot execute and a key the
// configuration does not allow. It knows nothing about what a key means.
func (r *Route) validateNodeLeases(m *machine.Machine, allow map[string][]string) error {
	declared := map[string]bool{}
	for _, name := range r.States() {
		declared[name] = true
	}
	type spanKeys struct {
		from, through string
		key           string
	}
	var held []spanKeys
	for _, span := range r.NodeLeases {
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
		if !r.reaches(from, through) {
			return refuse("R14: span %s..%s can never open: %q does not reach %q along the route's edges", from, through, from, through)
		}
		if len(span.Leases) == 0 {
			return refuse("R14: span %s..%s declares no leases", from, through)
		}
		if err := ValidateLeaseKeys(span.Leases); err != nil {
			return refuse("R14: span %s..%s: %v", from, through, err)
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
			if isMergeLease(key) && from != through {
				return refuse("R14: merge lease %q must be held on a single state, not span %s..%s", key, from, through)
			}
			// The allow-list binds what the agent that OPENS the span may require.
			// A missing entry means "may require none": an undeclared requirement is
			// the thing this check exists to prevent. A nil map is a caller that
			// supplied no configuration at all; a non-nil map, even an empty one, is a
			// configuration that declares what agents may require, so it fails closed.
			agent := r.Steps[from].Agent
			if allow != nil && !allowsKey(allow[agent], key) {
				allowed := strings.Join(allow[agent], ", ")
				if allowed == "" {
					allowed = "none"
				}
				return refuse("R14: agent %q may not require %q (allowed: %s)", agent, key, allowed)
			}
			// Two spans on one key are fine only when nested; a gap would release
			// and re-acquire the key mid-walk, and a re-acquire can fail.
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
	}
	return nil
}

// NodeLeaseUnion is every key any span of this route can require. The run holds
// one lease, and a lease cannot be widened once taken, so the holder acquires the
// union when the first span opens and shrinks it as spans close.
func (r *Route) NodeLeaseUnion() []string {
	seen := map[string]bool{}
	var keys []string
	for _, span := range r.NodeLeases {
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
