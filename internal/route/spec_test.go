// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package route

import (
	"os"
	"strings"
	"testing"
)

// surfaceFixture is the harness's request fact for the spec tests: a corpus of
// two suites and the selector's proposal (one suite, one scenario) the plan may
// widen but never narrow.
func surfaceFixture() *SurfaceManifest {
	return &SurfaceManifest{
		Version:   1,
		Suites:    []string{"10-things.yaml", "20-broad.yaml"},
		Scenarios: []string{"10-things.yaml#things list", "10-things.yaml#thing read", "20-broad.yaml#broad a"},
		Proposal: &StepSpec{
			Kind:        StepSpecKind,
			Suites:      []string{"10-things.yaml"},
			Scenarios:   []string{"10-things.yaml#things list"},
			DerivedFrom: StepSpecDerivedFrom{Routes: []string{"GET /v2/things"}, Stacks: []string{"dynamic-api-things"}},
		},
	}
}

// specBody is the parser fixture with a frozen selection on the build step and
// the api-check server it requires.
func specBody(t *testing.T, mutate func(*StepSpec)) string {
	t.Helper()
	spec := &StepSpec{
		Kind:        StepSpecKind,
		Suites:      []string{"10-things.yaml"},
		Scenarios:   []string{"10-things.yaml#things list"},
		DerivedFrom: StepSpecDerivedFrom{Routes: []string{"GET /v2/things"}, Stacks: []string{"dynamic-api-things"}},
	}
	if mutate != nil {
		mutate(spec)
	}
	spec.Digest = StepSpecDigest(spec)
	encoded := `{"agent": "implementer", "objective": "Make the change", "mcp": ["api-check"], "spec": {
      "kind": ` + quote(spec.Kind) + `,
      "suites": ` + quoteList(spec.Suites) + `,
      "scenarios": ` + quoteList(spec.Scenarios) + `,
      "derivedFrom": {"routes": ` + quoteList(spec.DerivedFrom.Routes) + `, "stacks": ` + quoteList(spec.DerivedFrom.Stacks) + `},
      "escalation": ` + escalationJSON(spec.Escalation) + `,
      "digest": ` + quote(spec.Digest) + `
    }}`
	_, body := fixture(t)
	return strings.Replace(body,
		`"build": {"agent": "implementer", "objective": "Make the change"}`,
		`"build": `+encoded, 1)
}

func quote(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `\"`) + `"`
}

func quoteList(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, value := range values {
		quoted = append(quoted, quote(value))
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func escalationJSON(escalation *StepSpecEscalation) string {
	if escalation == nil {
		return "null"
	}
	return `{"to": ` + quote(escalation.To) + `, "reason": ` + quote(escalation.Reason) + `}`
}

func specOptions(surface *SurfaceManifest) Options {
	return Options{
		Agents:       []string{"router", "planner", "implementer"},
		SpecialAgent: "orchestrator", Prompt: "Resolve issue #1",
		MCP:     map[string][]string{"router": nil, "planner": nil, "implementer": []string{"api-check"}},
		Surface: surface,
	}
}

func TestStepSpecFreezesTheSelection(t *testing.T) {
	m, _ := fixture(t)
	r, err := Parse([]byte(specBody(t, nil)), m, specOptions(surfaceFixture()))
	if err != nil {
		t.Fatalf("a valid frozen selection was refused: %v", err)
	}
	if r.Steps["build"].Spec == nil || len(r.Steps["build"].Spec.Digest) != 64 {
		t.Fatalf("the frozen selection was not carried: %+v", r.Steps["build"].Spec)
	}
}

// The digest is the freeze. This constant is the selector's canonical bytes for
// the same selection (tools/api-check surface_selection.go): if either side
// renames a member or reorders the struct, this test fails and the two tools
// stop agreeing about what was frozen.
func TestStepSpecDigestMatchesTheSelectorsCanonicalBytes(t *testing.T) {
	spec := &StepSpec{
		Kind:        StepSpecKind,
		Suites:      []string{"a"},
		Scenarios:   []string{"a#x"},
		DerivedFrom: StepSpecDerivedFrom{Routes: []string{"GET /x"}, Stacks: []string{"s"}},
	}
	const selectorDigest = "ca67b9dc0cbedc7321af5b54a36237fe4c08f5dcf138c37000a82d9703dba4db"
	if got := StepSpecDigest(spec); got != selectorDigest {
		t.Fatalf("digest = %s, want the selector's %s", got, selectorDigest)
	}
	// Unsorted input and an omitted derivedFrom member are the same selection.
	unsorted := &StepSpec{
		Kind:        StepSpecKind,
		Suites:      []string{"a", "a"},
		Scenarios:   []string{"a#x"},
		DerivedFrom: StepSpecDerivedFrom{},
	}
	if StepSpecDigest(unsorted) == selectorDigest {
		t.Fatal("an empty derivedFrom hashed like a written one")
	}
	unsorted.DerivedFrom = StepSpecDerivedFrom{Routes: []string{"GET /x"}, Stacks: []string{"s"}}
	if StepSpecDigest(unsorted) != selectorDigest {
		t.Fatal("duplicate and unsorted members changed the digest")
	}
}

func TestStepSpecRefusalArms(t *testing.T) {
	m, _ := fixture(t)
	cases := []struct {
		name    string
		mutate  func(*StepSpec)
		surface *SurfaceManifest
	}{
		{"wrong kind", func(s *StepSpec) { s.Kind = "bvt" }, surfaceFixture()},
		{"empty selection", func(s *StepSpec) { s.Suites = nil; s.Scenarios = nil }, surfaceFixture()},
		{"unknown suite", func(s *StepSpec) { s.Suites = []string{"99-nope.yaml"} }, surfaceFixture()},
		{"unknown scenario", func(s *StepSpec) { s.Scenarios = []string{"10-things.yaml#nope"} }, surfaceFixture()},
		{"scenario suite not listed", func(s *StepSpec) { s.Scenarios = append(s.Scenarios, "20-broad.yaml#broad a") }, surfaceFixture()},
		{"suite selects nothing", func(s *StepSpec) { s.Suites = append(s.Suites, "20-broad.yaml") }, surfaceFixture()},
		{"escalation target", func(s *StepSpec) {
			s.Escalation = &StepSpecEscalation{To: "half", Reason: "x"}
		}, surfaceFixture()},
		{"escalation not corpus", func(s *StepSpec) {
			s.Escalation = &StepSpecEscalation{To: "corpus", Reason: "x"}
		}, surfaceFixture()},
		{"no corpus supplied", nil, nil},
		{"proposal narrowed", func(s *StepSpec) {
			s.Scenarios = []string{"10-things.yaml#thing read"}
			s.Suites = []string{"10-things.yaml"}
		}, surfaceFixture()},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			body := specBody(t, test.mutate)
			if _, err := Parse([]byte(body), m, specOptions(test.surface)); err == nil || !strings.Contains(err.Error(), "R12") {
				t.Fatalf("case %q was accepted: %v", test.name, err)
			}
		})
	}
}

func TestStepSpecRefusesADigestMismatch(t *testing.T) {
	m, _ := fixture(t)
	spec := &StepSpec{Kind: StepSpecKind, Suites: []string{"10-things.yaml"},
		Scenarios: []string{"10-things.yaml#things list"}}
	spec.Digest = strings.Repeat("0", 64)
	body := specBody(t, nil)
	// Replace the digest the helper computed with the forged one.
	computed := StepSpecDigest(&StepSpec{Kind: StepSpecKind, Suites: []string{"10-things.yaml"},
		Scenarios:   []string{"10-things.yaml#things list"},
		DerivedFrom: StepSpecDerivedFrom{Routes: []string{"GET /v2/things"}, Stacks: []string{"dynamic-api-things"}}})
	body = strings.Replace(body, computed, spec.Digest, 1)
	if _, err := Parse([]byte(body), m, specOptions(surfaceFixture())); err == nil ||
		!strings.Contains(err.Error(), "digest") {
		t.Fatalf("a forged digest was accepted: %v", err)
	}
}

func TestStepSpecRefusesAMissingAPICheckServer(t *testing.T) {
	m, _ := fixture(t)
	body := strings.Replace(specBody(t, nil), `"mcp": ["api-check"]`, `"mcp": []`, 1)
	if _, err := Parse([]byte(body), m, specOptions(surfaceFixture())); err == nil ||
		!strings.Contains(err.Error(), "api-check MCP") {
		t.Fatalf("a spec without the api-check server was accepted: %v", err)
	}
}

func TestLoadSurfaceManifest(t *testing.T) {
	path := t.TempDir() + "/manifest.json"
	body := `{"version": 1, "suites": ["10-things.yaml"], "scenarios": ["10-things.yaml#things list"]}`
	if err := writeFile(path, body); err != nil {
		t.Fatal(err)
	}
	manifest, err := LoadSurfaceManifest(path)
	if err != nil {
		t.Fatalf("a valid manifest was refused: %v", err)
	}
	if manifest.Version != 1 || len(manifest.Suites) != 1 {
		t.Fatalf("manifest = %+v", manifest)
	}
	for name, invalid := range map[string]string{
		"version":   `{"version": 2, "suites": ["a"], "scenarios": ["a#x"]}`,
		"empty":     `{"version": 1, "suites": [], "scenarios": []}`,
		"duplicate": `{"version": 1, "suites": ["a", "a"], "scenarios": ["a#x"]}`,
		"unknown":   `{"version": 1, "suites": ["a"], "scenarios": ["a#x"], "extra": 1}`,
	} {
		if err := writeFile(path, invalid); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadSurfaceManifest(path); err == nil {
			t.Fatalf("manifest case %q was accepted", name)
		}
	}
}

func writeFile(path, body string) error {
	return os.WriteFile(path, []byte(body), 0o600)
}
