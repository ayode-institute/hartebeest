// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/route"
)

func frozenSpecForTest() *route.StepSpec {
	spec := &route.StepSpec{
		Kind:      route.StepSpecKind,
		Suites:    []string{"10-things.yaml"},
		Scenarios: []string{"10-things.yaml#things list", "10-things.yaml#thing read"},
	}
	spec.Digest = route.StepSpecDigest(spec)
	return spec
}

func writeSurfaceEvidenceFile(t *testing.T, body string) EvidenceRecord {
	t.Helper()
	path := filepath.Join(t.TempDir(), "api-check.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return EvidenceRecord{Name: "api-check", Artifact: path}
}

func TestSurfaceEvidenceAcceptsTheFrozenDigestAndScenarioSet(t *testing.T) {
	spec := frozenSpecForTest()
	record := writeSurfaceEvidenceFile(t, `{"passed": true, "selectionDigest": "`+spec.Digest+`", "scenarios": ["10-things.yaml#thing read", "10-things.yaml#things list"]}`)
	if err := validateSurfaceEvidence("api-checked-1", spec, []EvidenceRecord{record}); err != nil {
		t.Fatalf("a matching selection was refused: %v", err)
	}
	// No scenarios member is enough: the digest already names the selection.
	digestOnly := writeSurfaceEvidenceFile(t, `{"selectionDigest": "`+spec.Digest+`"}`)
	if err := validateSurfaceEvidence("api-checked-1", spec, []EvidenceRecord{digestOnly}); err != nil {
		t.Fatalf("a digest-only artifact was refused: %v", err)
	}
}

func TestSurfaceEvidenceRefusesAMismatchOrAbsence(t *testing.T) {
	spec := frozenSpecForTest()
	cases := map[string]string{
		"wrong digest":     `{"selectionDigest": "` + strings.Repeat("0", 64) + `"}`,
		"dropped scenario": `{"selectionDigest": "` + spec.Digest + `", "scenarios": ["10-things.yaml#things list"]}`,
		"added scenario":   `{"selectionDigest": "` + spec.Digest + `", "scenarios": ["10-things.yaml#things list", "10-things.yaml#thing read", "20-broad.yaml#broad a"]}`,
		"absent":           `{"passed": true}`,
	}
	for name, body := range cases {
		record := writeSurfaceEvidenceFile(t, body)
		if err := validateSurfaceEvidence("api-checked-1", spec, []EvidenceRecord{record}); err == nil {
			t.Fatalf("case %q was accepted", name)
		}
	}
}
