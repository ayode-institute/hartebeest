// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package router chooses one edge of a planned walk from the evidence the state
// just produced.
//
// A route is a graph, not a list: the machine declares the edges leaving a state
// and the condition under which each may fire, and the walk is decided at run
// time, one edge at a time, from what actually happened. Guards select and
// preconditions veto; neither is a suggestion. Exactly one edge fires, or the
// walk stops — an unroutable state is reported with the guards that were
// considered, never resolved by falling back to an arbitrary successor.
package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

// ErrRouting classifies every refusal to choose an edge.
var ErrRouting = errors.New("routing refused")

// maxArtifactBytes bounds one evidence artifact read for guard evaluation.
const maxArtifactBytes = 4 << 20

// Evidence is one accepted evidence item and the artifact that carries it.
type Evidence struct {
	Name string
	Path string
}

// Input is everything a routing decision is allowed to depend on.
type Input struct {
	Machine *machine.Machine
	// From is the state the walk has just finished.
	From string
	// History is every evidence item accepted so far, oldest first. Guards read
	// it by name, so a guard cannot see evidence the run never produced.
	History []Evidence
}

// Decision is the chosen edge.
type Decision struct {
	From  string
	To    string
	Edge  machine.Edge
	Guard machine.Guard
	// Value is the scalar the first guard read from the evidence, rendered the
	// way an @state row names a decision ("request_changes", "true", "3").
	Value string
}

// EdgeResult is one edge out of a state and whether its guards hold, with the
// reason a reader needs when they do not.
type EdgeResult struct {
	To        string
	Reason    string
	Value     string
	Satisfied bool
}

// Evaluate reports every edge out of input.From against input.History. Select
// decides; this explains, so a caller that must show its working — a human, a
// contract test, a resolver command — reads the same rule the runner applies
// instead of re-implementing it.
func Evaluate(input Input) ([]EdgeResult, error) {
	if input.Machine == nil {
		return nil, fmt.Errorf("%w: a machine is required", ErrRouting)
	}
	state, ok := input.Machine.States[input.From]
	if !ok {
		return nil, fmt.Errorf("%w: state %q is not declared", ErrRouting, input.From)
	}
	results := make([]EdgeResult, 0, len(state.Next))
	for _, edge := range state.Next {
		reason, value, matched := evaluate(edge, input.History)
		results = append(results, EdgeResult{To: edge.To, Reason: reason, Value: value, Satisfied: matched})
	}
	return results, nil
}

// Select chooses exactly one edge out of the given state.
func Select(input Input) (Decision, error) {
	results, err := Evaluate(input)
	if err != nil {
		return Decision{}, err
	}
	if len(results) == 0 {
		return Decision{}, fmt.Errorf("%w: state %q declares no edge", ErrRouting, input.From)
	}
	state := input.Machine.States[input.From]
	var fired []Decision
	considered := make([]string, 0, len(results))
	for index, result := range results {
		considered = append(considered, fmt.Sprintf("-> %s: %s", result.To, result.Reason))
		if !result.Satisfied {
			continue
		}
		edge := state.Next[index]
		fired = append(fired, Decision{From: input.From, To: edge.To, Edge: edge, Guard: firstGuard(edge), Value: result.Value})
	}
	switch len(fired) {
	case 1:
		return fired[0], nil
	case 0:
		return Decision{}, fmt.Errorf("%w: no edge out of %q is satisfied (%s)",
			ErrRouting, input.From, strings.Join(considered, "; "))
	default:
		names := make([]string, 0, len(fired))
		for _, decision := range fired {
			names = append(names, decision.To)
		}
		return Decision{}, fmt.Errorf("%w: %d edges out of %q are satisfied at once (%s); the machine is ambiguous",
			ErrRouting, len(fired), input.From, strings.Join(names, ", "))
	}
}

// Reason states, for the journal, why this edge fired.
func (d Decision) Reason() string {
	if len(d.Edge.When) == 0 {
		return "unconditional"
	}
	parts := make([]string, 0, len(d.Edge.When))
	for _, guard := range d.Edge.When {
		if len(guard.Equals) > 0 {
			parts = append(parts, fmt.Sprintf("%s.%s equals %s", guard.Evidence, guard.Field, strings.TrimSpace(string(guard.Equals))))
			continue
		}
		values := make([]string, 0, len(guard.In))
		for _, value := range guard.In {
			values = append(values, strings.TrimSpace(string(value)))
		}
		parts = append(parts, fmt.Sprintf("%s.%s is one of [%s]", guard.Evidence, guard.Field, strings.Join(values, ", ")))
	}
	return strings.Join(parts, " and ")
}

func firstGuard(edge machine.Edge) machine.Guard {
	if len(edge.When) == 0 {
		return machine.Guard{}
	}
	return edge.When[0]
}

// evaluate reports whether every guard on the edge holds, why, and the value
// the first guard read. The value is the decision an @state row records.
func evaluate(edge machine.Edge, history []Evidence) (string, string, bool) {
	if len(edge.When) == 0 {
		return "unconditional", "", true
	}
	first := ""
	for index, guard := range edge.When {
		value, err := guardValue(guard, history)
		if err != nil {
			return err.Error(), "", false
		}
		if !matches(guard, value) {
			return fmt.Sprintf("%s.%s is %s, which the guard does not accept", guard.Evidence, guard.Field, render(value)), "", false
		}
		if index == 0 {
			first = render(value)
		}
	}
	return "satisfied", first, true
}

// FieldValue reads one dotted field from the newest artifact named evidenceName
// in history and renders it as the scalar an @state decision records. It uses
// the same artifact resolution and lookup as guards, so a machine-declared
// suspension reads exactly what its guard read.
func FieldValue(history []Evidence, evidenceName, field string) (string, error) {
	document, err := newestEvidenceDocument(history, evidenceName)
	if err != nil {
		return "", err
	}
	value, err := evidenceField(document, evidenceName, field)
	if err != nil {
		return "", fmt.Errorf("evidence %q: field %s.%s: %v", evidenceName, evidenceName, field, err)
	}
	return render(value), nil
}

func newestEvidenceDocument(history []Evidence, evidenceName string) (any, error) {
	var artifact string
	for index := len(history) - 1; index >= 0; index-- {
		if history[index].Name == evidenceName {
			artifact = history[index].Path
			break
		}
	}
	if artifact == "" {
		return nil, fmt.Errorf("evidence %q was not produced by this run", evidenceName)
	}
	document, err := readDocument(artifact)
	if err != nil {
		return nil, fmt.Errorf("evidence %q: %v", evidenceName, err)
	}
	return document, nil
}

// guardValue reads the guard's field out of the named evidence artifact.
func guardValue(guard machine.Guard, history []Evidence) (any, error) {
	var artifact string
	for index := len(history) - 1; index >= 0; index-- {
		if history[index].Name == guard.Evidence {
			artifact = history[index].Path
			break
		}
	}
	if artifact == "" {
		return nil, fmt.Errorf("evidence %q was not produced by this run", guard.Evidence)
	}
	document, err := readDocument(artifact)
	if err != nil {
		return nil, fmt.Errorf("evidence %q: %v", guard.Evidence, err)
	}
	value, err := lookup(document, guard.Field)
	if err != nil {
		return nil, fmt.Errorf("evidence %q: field %s.%s: %v", guard.Evidence, guard.Evidence, guard.Field, err)
	}
	return value, nil
}

func readDocument(path string) (any, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxArtifactBytes {
		return nil, fmt.Errorf("artifact is %d bytes; the guard limit is %d", info.Size(), maxArtifactBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.UseNumber()
	var document any
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("artifact is not a JSON document: %v", err)
	}
	return document, nil
}

// lookup walks a dotted field path; a numeric segment indexes an array.
func lookup(document any, field string) (any, error) {
	current := document
	for _, segment := range strings.Split(strings.TrimPrefix(field, "."), ".") {
		if segment == "" {
			continue
		}
		switch node := current.(type) {
		case map[string]any:
			value, ok := node[segment]
			if !ok {
				return nil, fmt.Errorf("field %q is absent", field)
			}
			current = value
		case []any:
			index, err := strconv.Atoi(segment)
			if err != nil || index < 0 || index >= len(node) {
				return nil, fmt.Errorf("field %q indexes an array with %q", field, segment)
			}
			current = node[index]
		default:
			return nil, fmt.Errorf("field %q path reaches a %T", field, current)
		}
	}
	return current, nil
}

func matches(guard machine.Guard, value any) bool {
	if len(guard.Equals) > 0 {
		want, ok := decode(guard.Equals)
		return ok && equal(value, want)
	}
	for _, candidate := range guard.In {
		want, ok := decode(candidate)
		if ok && equal(value, want) {
			return true
		}
	}
	return false
}

func decode(raw json.RawMessage) (any, bool) {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	return value, true
}

func equal(a, b any) bool {
	left, leftOK := canonical(a)
	right, rightOK := canonical(b)
	return leftOK && rightOK && left == right
}

// canonical renders a scalar so JSON numbers compare by value ("1" and "1.0"
// are the same number). Structures never compare equal.
func canonical(value any) (string, bool) {
	switch node := value.(type) {
	case string:
		return "s:" + node, true
	case bool:
		return "b:" + strconv.FormatBool(node), true
	case nil:
		return "n:", true
	case json.Number:
		number, err := strconv.ParseFloat(node.String(), 64)
		if err != nil {
			return "", false
		}
		return "d:" + strconv.FormatFloat(number, 'g', -1, 64), true
	default:
		return "", false
	}
}

func render(value any) string {
	if text, ok := canonical(value); ok {
		return strings.TrimPrefix(strings.TrimPrefix(text, "s:"), ":")
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return string(encoded)
}

// Probe decides one entry precondition. A probe returns nil when the condition
// holds and an error naming the unmet condition when it does not.
type Probe func(ctx context.Context, env Env) error

// Env is the run context a probe may inspect.
type Env struct {
	Cwd         string
	Machine     *machine.Machine
	History     []Evidence
	InstanceDir string
	explain     bool
	// Judge is asked when a requirement declares no mechanical probe. It returns
	// the entering agent's own determination, never the router's guess.
	Judge func(ctx context.Context, condition string) error
}

// probes is the reviewed set of built-in mechanical checks a machine edge may
// name. Client-declared step budgets are resolved from the machine's budgets as
// "budget:<id>" rather than hardcoded here.
var probes = map[string]Probe{
	"checkout-present":     probeCheckoutPresent,
	"checkout-clean":       probeCheckoutClean,
	"plan-approved":        probePlanApproved,
	"findings-disposed":    probeFindingsDisposed,
	"plan-check":           probePlanCheck,
	"plan-review-routing":  probePlanReviewRouting,
	"plan-review-decision": probePlanReviewDecision,
	"verdict-findings":     probeVerdictFindings,
	"delivery-reason":      probeDeliveryReason,
	"delivery-evidence":    probeDeliveryEvidence,
	"delivery-opened":      probeDeliveryOpened,
	"delivery-code":        probeDeliveryCode,
	"delivery-none":        probeDeliveryNone,
}

// resolveRequirementProbe resolves one requirement. The "evidence" check is
// declarative: its assertion lives in the requirement's own fields, so the
// runtime needs no client-specific probe name.
func resolveRequirementProbe(requirement machine.Requirement, env Env) (Probe, bool) {
	if requirement.Check == "evidence" {
		req := requirement
		return func(ctx context.Context, env Env) error {
			return probeEvidenceRequirement(ctx, env, req)
		}, true
	}
	return resolveProbe(requirement.Check, env)
}

// resolveProbe returns the probe a requirement's check names. A "budget:<id>"
// requirement is resolved from the loaded machine's client-declared budgets.
func resolveProbe(name string, env Env) (Probe, bool) {
	if id, ok := strings.CutPrefix(name, "budget:"); ok {
		if env.Machine == nil {
			return nil, false
		}
		if _, ok := env.Machine.Budgets[id]; !ok {
			return nil, false
		}
		return func(ctx context.Context, env Env) error { return probeBudget(ctx, env, id) }, true
	}
	if probe, ok := probes[name]; ok {
		return probe, true
	}
	if probe, ok := legacyProbes[name]; ok {
		// Deprecated compatibility path for machine documents frozen before
		// client-declared budgets; removed with the legacy probes.
		return probe, true
	}
	return nil, false
}

// probeBudget enforces one client-declared completed-visit budget. A completed
// visit is one accepted item of the target state's declared exit evidence.
func probeBudget(_ context.Context, env Env, id string) error {
	if env.Machine == nil {
		return fmt.Errorf("budget %q requires a machine", id)
	}
	budget, ok := env.Machine.Budgets[id]
	if !ok {
		return fmt.Errorf("budget %q is not declared", id)
	}
	state, ok := env.Machine.States[budget.TargetStep]
	if !ok {
		return fmt.Errorf("budget %q targetStep %q is not a declared state", id, budget.TargetStep)
	}
	used := 0
	for _, item := range env.History {
		for _, evidence := range state.Exit {
			if item.Name == evidence {
				used++
				break
			}
		}
	}
	if used >= budget.Limit {
		description := budget.Description
		if strings.TrimSpace(description) == "" {
			description = id
		}
		return fmt.Errorf("budget %q exhausted (%d of %d completed visits to %q): %s",
			id, used, budget.Limit, budget.TargetStep, description)
	}
	return nil
}

// KnownCheck reports whether a requirement's check is one this router can
// decide statically or as a client-declared budget identifier.
func KnownCheck(name string) bool {
	if name == "evidence" {
		return true
	}
	if _, ok := probes[name]; ok {
		return true
	}
	if _, ok := legacyProbes[name]; ok {
		return true
	}
	id, ok := strings.CutPrefix(name, "budget:")
	return ok && id != ""
}

// KnownCheckFor reports whether machine can decide name: a built-in check or a
// budget declared by that machine.
func KnownCheckFor(m *machine.Machine, name string) bool {
	if name == "evidence" {
		return true
	}
	if id, ok := strings.CutPrefix(name, "budget:"); ok {
		if m == nil {
			return false
		}
		_, ok := m.Budgets[id]
		return ok
	}
	if _, ok := probes[name]; ok {
		return true
	}
	_, ok := legacyProbes[name]
	return ok
}

// Checks lists the registered probes, sorted for a stable message.
func Checks() []string {
	names := make([]string, 0, len(probes)+len(legacyProbes)+1)
	for name := range probes {
		names = append(names, name)
	}
	for name := range legacyProbes {
		names = append(names, name)
	}
	names = append(names, "evidence")
	sortStrings(names)
	return names
}

// Entry enforces the target state's preconditions before the walk enters it.
// A veto is a stop: the guard already decided where to go, so a shut door is
// reported, never rerouted around.
func Entry(ctx context.Context, edge machine.Edge, env Env) error {
	for _, requirement := range edge.Requires {
		probe, ok := resolveRequirementProbe(requirement, env)
		if !ok {
			if requirement.Check == "judgement" && env.Judge != nil {
				if err := env.Judge(ctx, requirement.Condition); err != nil {
					return fmt.Errorf("%w: precondition %s is unmet: %v", ErrRouting, requirement.Condition, err)
				}
				continue
			}
			return fmt.Errorf("%w: precondition %s names check %q, which this router cannot decide",
				ErrRouting, requirement.Condition, requirement.Check)
		}
		if err := probe(ctx, env); err != nil {
			return fmt.Errorf("%w: precondition %s (%s) is unmet: %w",
				ErrRouting, requirement.Condition, requirement.Check, err)
		}
	}
	return nil
}

// RequirementStatus is one entry precondition and whether it currently holds.
//
// It exists so the agent that chooses the evidence can see a shut door before it
// walks into it: a requirement is enforced at entry, where a refusal is a stop,
// so an agent that cannot see the gate can only discover it after the step's
// work is spent.
type RequirementStatus struct {
	Condition    string
	Check        string
	Satisfied    bool
	Deferred     bool
	Unverifiable bool
	Detail       string
}

// Explain reports each entry precondition of edge against env without deciding
// the edge. A requirement whose check this router cannot decide is reported as
// unverifiable rather than satisfied: unknown is not a pass.
func Explain(ctx context.Context, edge machine.Edge, env Env) []RequirementStatus {
	env.explain = true
	statuses := make([]RequirementStatus, 0, len(edge.Requires))
	for _, requirement := range edge.Requires {
		status := RequirementStatus{Condition: requirement.Condition, Check: requirement.Check}
		switch probe, ok := resolveRequirementProbe(requirement, env); {
		case ok:
			if err := probe(ctx, env); errors.Is(err, errPlanCheckDeferred) {
				status.Deferred = true
				status.Detail = err.Error()
			} else if err != nil {
				status.Detail = err.Error()
			} else {
				status.Satisfied = true
			}
		case requirement.Check == "judgement" && env.Judge != nil:
			if err := env.Judge(ctx, requirement.Condition); err != nil {
				status.Detail = err.Error()
			} else {
				status.Satisfied = true
			}
		default:
			status.Unverifiable = true
			status.Detail = fmt.Sprintf("this router cannot decide check %q", requirement.Check)
		}
		statuses = append(statuses, status)
	}
	return statuses
}

func sortStrings(values []string) {
	for outer := 1; outer < len(values); outer++ {
		for inner := outer; inner > 0 && values[inner] < values[inner-1]; inner-- {
			values[inner], values[inner-1] = values[inner-1], values[inner]
		}
	}
}
