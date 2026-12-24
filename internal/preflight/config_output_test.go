// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package preflight

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestNonAgentsProvenanceOutputMismatchRefusesP3(t *testing.T) {
	fixture := newPreflightTestFixture(t)
	runTestGit(t, fixture.root, "rm", "--cached", "-q", "agents.json")
	configBody := []byte("{\"verified\":true}\n")
	sourceBody := []byte("source-declaration\n")
	outputBody := []byte("packet-manifest\n")
	configPath := filepath.Join(fixture.root, "generated", "agents.json")
	outputPath := filepath.Join(fixture.root, "generated", "packets", "planner", "manifest.json")
	manifestPath := filepath.Join(fixture.root, "generated", "provenance.json")
	writeTestFile(t, configPath, configBody, 0o600)
	writeTestFile(t, filepath.Join(fixture.root, "source.json"), sourceBody, 0o600)
	writeTestFile(t, outputPath, outputBody, 0o600)
	manifest := configProvenance{
		Version: 1, Kind: "hc.compile",
		Sources: []configProvenanceFile{{Path: "source.json", SHA256: testDigest(sourceBody)}},
		Outputs: []configProvenanceFile{{Path: "agents.json", SHA256: testDigest(configBody)}, {Path: "packets/planner/manifest.json", SHA256: testDigest(outputBody)}},
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, manifestPath, append(encoded, '\n'), 0o600)
	mutatedBody := append(outputBody, []byte("changed\n")...)
	writeTestFile(t, outputPath, mutatedBody, 0o600)
	fixture.options.ConfigPath = configPath

	preparation, err := Prepare(context.Background(), fixture.options)
	requirePreflightRule(t, err, "P3")
	if preparation == nil || preparation.Record.Failure == nil || preparation.Record.Failure.Kind != "preparation" || preparation.Record.Failure.Rule != "P3" {
		t.Fatalf("failure record = %+v", preparation)
	}
	message := preparation.Record.Failure.Message
	for _, want := range []string{"packets/planner/manifest.json", testDigest(outputBody), testDigest(mutatedBody)} {
		if !strings.Contains(message, want) {
			t.Fatalf("failure message %q does not name %q", message, want)
		}
	}
}
