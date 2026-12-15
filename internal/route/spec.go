// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package route

// Issue #8474 step 2: a step may declare the exact api-check selection it
// executes. The selector (tools/api-check `select-surface`) derives the
// proposal; the harness supplies it as a request fact; the planner may widen
// it; this file freezes the result into the plan and makes the execution prove
// it ran the same selection.
//
// The digest is the freeze. It is sha256 over EXACTLY {kind, suites, scenarios,
// derivedFrom, escalation} with sorted members and the selector's member names
// and order, so both sides compute one value for one selection. `blocked` is a
// selector-only fact and is not part of the frozen object.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// StepSpecKind is the only selection kind a step may freeze.
const StepSpecKind = "api-check-selection"

// maxSurfaceManifestBytes bounds the harness-supplied manifest.
const maxSurfaceManifestBytes = 1 << 20

// StepSpecDerivedFrom is the request fact the planner widened: the routes and
// stacks the selector attributed the change to.
type StepSpecDerivedFrom struct {
	Routes []string `json:"routes"`
	Stacks []string `json:"stacks"`
}

// StepSpecEscalation records why the selector chose the whole corpus.
type StepSpecEscalation struct {
	To     string `json:"to"`
	Reason string `json:"reason"`
}

// StepSpec is the frozen api-check selection a step executes. Suites and
// Scenarios use the selector's identities: `<suite file>#<scenario name>`.
type StepSpec struct {
	Kind        string              `json:"kind"`
	Suites      []string            `json:"suites"`
	Scenarios   []string            `json:"scenarios"`
	DerivedFrom StepSpecDerivedFrom `json:"derivedFrom"`
	Escalation  *StepSpecEscalation `json:"escalation,omitempty"`
	Digest      string              `json:"digest"`
}

// SurfaceManifest is the harness's request fact: the corpus the selection must
// exist inside, and the selector's proposal the plan may widen but never
// narrow. A route declaring a spec is refused when the request supplies no
// manifest, because an unchecked selection is not a freeze.
type SurfaceManifest struct {
	Version   int       `json:"version"`
	Suites    []string  `json:"suites"`
	Scenarios []string  `json:"scenarios"`
	Proposal  *StepSpec `json:"proposal,omitempty"`
}

// LoadSurfaceManifest reads and validates the harness's manifest. A version
// other than 1, an empty corpus, or a duplicate identity fails closed.
func LoadSurfaceManifest(path string) (*SurfaceManifest, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("a surface manifest path is required")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("surface manifest %s is not a regular file", path)
	}
	if info.Size() > maxSurfaceManifestBytes {
		return nil, fmt.Errorf("surface manifest %s is %d bytes; the limit is %d", path, info.Size(), maxSurfaceManifestBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var manifest SurfaceManifest
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		return nil, fmt.Errorf("surface manifest %s: %v", path, err)
	}
	if manifest.Version != 1 {
		return nil, fmt.Errorf("surface manifest %s: version %d is not 1", path, manifest.Version)
	}
	if len(manifest.Suites) == 0 || len(manifest.Scenarios) == 0 {
		return nil, fmt.Errorf("surface manifest %s: the corpus is empty", path)
	}
	if err := requireUnique("suite", manifest.Suites); err != nil {
		return nil, fmt.Errorf("surface manifest %s: %v", path, err)
	}
	if err := requireUnique("scenario", manifest.Scenarios); err != nil {
		return nil, fmt.Errorf("surface manifest %s: %v", path, err)
	}
	return &manifest, nil
}

// StepSpecDigest is the one digest both the selector and the freeze compute.
// Nil slices are canonicalised to empty ones so a plan that omits an empty
// `derivedFrom` member still hashes the same as one that writes it.
func StepSpecDigest(spec *StepSpec) string {
	if spec == nil {
		return ""
	}
	canonical := struct {
		Kind        string              `json:"kind"`
		Suites      []string            `json:"suites"`
		Scenarios   []string            `json:"scenarios"`
		DerivedFrom StepSpecDerivedFrom `json:"derivedFrom"`
		Escalation  *StepSpecEscalation `json:"escalation,omitempty"`
	}{
		Kind:        spec.Kind,
		Suites:      sortedUniqueCopy(spec.Suites),
		Scenarios:   sortedUniqueCopy(spec.Scenarios),
		DerivedFrom: StepSpecDerivedFrom{Routes: sortedUniqueCopy(spec.DerivedFrom.Routes), Stacks: sortedUniqueCopy(spec.DerivedFrom.Stacks)},
		Escalation:  spec.Escalation,
	}
	encoded, err := json.Marshal(canonical)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func sortedUniqueCopy(values []string) []string {
	seen := map[string]bool{}
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func requireUnique(what string, values []string) error {
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			return fmt.Errorf("an empty %s identity", what)
		}
		if seen[value] {
			return fmt.Errorf("the %s identity %q appears twice", what, value)
		}
		seen[value] = true
	}
	return nil
}

// validateStepSpecs is R12: shape, existence in the supplied corpus, internal
// consistency, the corpus-equality an escalation asserts, the frozen digest,
// and widening-only against the proposal.
func validateStepSpecs(steps map[string]Step, options Options) error {
	names := make([]string, 0, len(steps))
	for name := range steps {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		step := steps[name]
		if step.Spec == nil {
			continue
		}
		if err := validateStepSpec(name, step, options); err != nil {
			return err
		}
	}
	return nil
}

func validateStepSpec(name string, step Step, options Options) error {
	spec := step.Spec
	if spec.Kind != StepSpecKind {
		return refuse("R12: state %q freezes selection kind %q; the only kind is %q", name, spec.Kind, StepSpecKind)
	}
	if options.Surface == nil {
		return refuse("R12: state %q freezes an api-check selection and the request supplies no surface corpus to check it against", name)
	}
	if len(spec.Suites) == 0 || len(spec.Scenarios) == 0 {
		return refuse("R12: state %q declares an empty selection", name)
	}
	if err := requireUnique("suite", spec.Suites); err != nil {
		return refuse("R12: state %q: %v", name, err)
	}
	if err := requireUnique("scenario", spec.Scenarios); err != nil {
		return refuse("R12: state %q: %v", name, err)
	}
	corpusSuites := map[string]bool{}
	for _, suite := range options.Surface.Suites {
		corpusSuites[suite] = true
	}
	corpusScenarios := map[string]bool{}
	for _, scenario := range options.Surface.Scenarios {
		corpusScenarios[scenario] = true
	}
	declaredSuites := map[string]bool{}
	for _, suite := range spec.Suites {
		if !corpusSuites[suite] {
			return refuse("R12: state %q selects suite %q, which the corpus does not carry", name, suite)
		}
		declaredSuites[suite] = true
	}
	suiteScenarioCount := map[string]int{}
	for _, scenario := range spec.Scenarios {
		if !corpusScenarios[scenario] {
			return refuse("R12: state %q selects scenario %q, which the corpus does not carry", name, scenario)
		}
		suite, _, ok := strings.Cut(scenario, "#")
		if !ok || suite == "" {
			return refuse("R12: state %q selects %q, which is not of the form <suite>#<scenario>", name, scenario)
		}
		if !declaredSuites[suite] {
			return refuse("R12: state %q selects scenario %q from suite %q, which the selection does not list", name, scenario, suite)
		}
		suiteScenarioCount[suite]++
	}
	for _, suite := range spec.Suites {
		if suiteScenarioCount[suite] == 0 {
			return refuse("R12: state %q lists suite %q with no selected scenario: a suite that selects nothing is not a widening", name, suite)
		}
	}
	if spec.Escalation != nil {
		if spec.Escalation.To != "corpus" {
			return refuse("R12: state %q escalates to %q; the only escalation target is corpus", name, spec.Escalation.To)
		}
		if !sameStringSet(spec.Suites, options.Surface.Suites) || !sameStringSet(spec.Scenarios, options.Surface.Scenarios) {
			return refuse("R12: state %q declares a corpus escalation but its selection is not the whole corpus", name)
		}
	}
	if digest := StepSpecDigest(spec); spec.Digest == "" || digest != spec.Digest {
		return refuse("R12: state %q declares digest %q; the selection's digest is %s (the plan and the selector disagree about what is frozen)", name, spec.Digest, digest)
	}
	if options.Surface.Proposal != nil {
		for _, suite := range options.Surface.Proposal.Suites {
			if !declaredSuites[suite] {
				return refuse("R12: state %q drops proposal suite %q; the planner may widen the selection, never narrow it", name, suite)
			}
		}
		declaredScenarios := map[string]bool{}
		for _, scenario := range spec.Scenarios {
			declaredScenarios[scenario] = true
		}
		for _, scenario := range options.Surface.Proposal.Scenarios {
			if !declaredScenarios[scenario] {
				return refuse("R12: state %q drops proposal scenario %q; the planner may widen the selection, never narrow it", name, scenario)
			}
		}
		if options.Surface.Proposal.Escalation != nil && spec.Escalation == nil {
			return refuse("R12: state %q narrows an escalated proposal to a partial selection", name)
		}
	}
	if !contains(step.MCP, "api-check") {
		return refuse("R12: state %q freezes an api-check selection but does not declare the api-check MCP server", name)
	}
	return nil
}

func sameStringSet(left, right []string) bool {
	leftSet := map[string]bool{}
	for _, value := range left {
		leftSet[value] = true
	}
	rightSet := map[string]bool{}
	for _, value := range right {
		rightSet[value] = true
	}
	if len(leftSet) != len(rightSet) {
		return false
	}
	for value := range leftSet {
		if !rightSet[value] {
			return false
		}
	}
	return true
}
