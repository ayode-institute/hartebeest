// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package preflight

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigRefusals(t *testing.T) {
	t.Run("tracked config differs from HEAD", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		writeTestFile(t, filepath.Join(fixture.root, "agents.json"), []byte("{\"changed\":true}\n"), 0o600)
		_, err := Prepare(context.Background(), fixture.options)
		requirePreflightRule(t, err, "P3")
	})
	t.Run("missing config", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		if err := os.Remove(filepath.Join(fixture.root, "agents.json")); err != nil {
			t.Fatal(err)
		}
		_, err := Prepare(context.Background(), fixture.options)
		requirePreflightRule(t, err, "P3")
	})
	t.Run("symlink config", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		if err := os.Remove(filepath.Join(fixture.root, "agents.json")); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(fixture.root, "real.json"), []byte("{}\n"), 0o600)
		if err := os.Symlink(filepath.Join(fixture.root, "real.json"), filepath.Join(fixture.root, "agents.json")); err != nil {
			t.Fatal(err)
		}
		_, err := Prepare(context.Background(), fixture.options)
		requirePreflightRule(t, err, "P3")
	})
	t.Run("mismatched non-agents output", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		runTestGit(t, fixture.root, "rm", "--cached", "-q", "agents.json")
		configPath := filepath.Join(fixture.root, "generated", "agents.json")
		outputPath := filepath.Join(fixture.root, "generated", "packets", "planner", "manifest.json")
		configBody := []byte("{\"verified\":true}\n")
		sourceBody := []byte("source-declaration\n")
		writeTestFile(t, configPath, configBody, 0o600)
		writeTestFile(t, filepath.Join(fixture.root, "source.json"), sourceBody, 0o600)
		writeTestFile(t, outputPath, []byte("changed-output\n"), 0o600)
		manifest := configProvenance{Version: 1, Kind: "hc.compile",
			Sources: []configProvenanceFile{{Path: "source.json", SHA256: testDigest(sourceBody)}},
			Outputs: []configProvenanceFile{{Path: "agents.json", SHA256: testDigest(configBody)}, {Path: "packets/planner/manifest.json", SHA256: testDigest([]byte("recorded-output\n"))}},
		}
		encoded, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(fixture.root, "generated", "provenance.json"), append(encoded, '\n'), 0o600)
		fixture.options.ConfigPath = configPath
		_, err = Prepare(context.Background(), fixture.options)
		requirePreflightRule(t, err, "P3")
	})
	t.Run("missing non-agents output", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		runTestGit(t, fixture.root, "rm", "--cached", "-q", "agents.json")
		configPath := filepath.Join(fixture.root, "generated", "agents.json")
		configBody := []byte("{\"verified\":true}\n")
		sourceBody := []byte("source-declaration\n")
		writeTestFile(t, configPath, configBody, 0o600)
		writeTestFile(t, filepath.Join(fixture.root, "source.json"), sourceBody, 0o600)
		manifest := configProvenance{Version: 1, Kind: "hc.compile",
			Sources: []configProvenanceFile{{Path: "source.json", SHA256: testDigest(sourceBody)}},
			Outputs: []configProvenanceFile{{Path: "agents.json", SHA256: testDigest(configBody)}, {Path: "packets/planner/manifest.json", SHA256: testDigest([]byte("recorded-output\n"))}},
		}
		encoded, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(fixture.root, "generated", "provenance.json"), append(encoded, '\n'), 0o600)
		fixture.options.ConfigPath = configPath
		_, err = Prepare(context.Background(), fixture.options)
		requirePreflightRule(t, err, "P3")
	})
	t.Run("output path escapes worktree", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		runTestGit(t, fixture.root, "rm", "--cached", "-q", "agents.json")
		configPath := filepath.Join(fixture.root, "generated", "agents.json")
		configBody := []byte("{\"verified\":true}\n")
		sourceBody := []byte("source-declaration\n")
		writeTestFile(t, configPath, configBody, 0o600)
		writeTestFile(t, filepath.Join(fixture.root, "source.json"), sourceBody, 0o600)
		manifest := configProvenance{Version: 1, Kind: "hc.compile",
			Sources: []configProvenanceFile{{Path: "source.json", SHA256: testDigest(sourceBody)}},
			Outputs: []configProvenanceFile{{Path: "agents.json", SHA256: testDigest(configBody)}, {Path: "../../outside.json", SHA256: testDigest([]byte("outside\n"))}},
		}
		encoded, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(fixture.root, "generated", "provenance.json"), append(encoded, '\n'), 0o600)
		fixture.options.ConfigPath = configPath
		_, err = Prepare(context.Background(), fixture.options)
		requirePreflightRule(t, err, "P3")
	})
}

func TestUntrackedConfigWithoutProvenanceRefuses(t *testing.T) {
	fixture := newPreflightTestFixture(t)
	runTestGit(t, fixture.root, "rm", "--cached", "-q", "agents.json")
	preparation, err := Prepare(context.Background(), fixture.options)
	requirePreflightRule(t, err, "P3")
	if preparation == nil || preparation.Record.Config.Tracked || preparation.Record.Config.Source != "" {
		t.Fatalf("untracked config was unexpectedly authenticated: %+v", preparation)
	}
}

func TestMatchingConfigIsAccepted(t *testing.T) {
	t.Run("tracked clean", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		path := filepath.Join(fixture.root, "agents.json")
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		preparation := prepareTestFixture(t, fixture)
		record := preparation.Record.Config
		head := runTestGit(t, fixture.root, "rev-parse", "HEAD")
		if record.Path != path || record.SHA256 != testDigest(before) || record.Source != "git:"+head+":agents.json" || !record.Tracked || !record.Clean {
			t.Fatalf("tracked config record = %+v", record)
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Fatal("preparation rewrote a tracked-clean config")
		}
	})

	t.Run("provenance verified", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		runTestGit(t, fixture.root, "rm", "--cached", "-q", "agents.json")
		configBody := []byte("{\"verified\":true}\n")
		sourceBody := []byte("source-declaration\n")
		outputBody := []byte("packet-manifest\n")
		configPath := filepath.Join(fixture.root, "generated", "agents.json")
		sourcePath := filepath.Join(fixture.root, "source.json")
		outputPath := filepath.Join(fixture.root, "generated", "packets", "planner", "manifest.json")
		manifestPath := filepath.Join(fixture.root, "generated", "provenance.json")
		writeTestFile(t, configPath, configBody, 0o600)
		writeTestFile(t, sourcePath, sourceBody, 0o600)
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
		fixture.options.ConfigPath = configPath

		preparation := prepareTestFixture(t, fixture)
		record := preparation.Record.Config
		if record.Path != configPath || record.SHA256 != testDigest(configBody) || record.Source != "provenance:"+manifestPath || record.ManifestPath != manifestPath || record.ManifestSHA256 != testDigest(append(encoded, '\n')) {
			t.Fatalf("provenance config record = %+v", record)
		}
		if len(record.Sources) != 1 || record.Sources[0].Path != "source.json" || record.Sources[0].SHA256 != testDigest(sourceBody) || record.SourcesSHA256 == "" {
			t.Fatalf("provenance sources = %+v", record.Sources)
		}
		for path, want := range map[string][]byte{configPath: configBody, sourcePath: sourceBody, outputPath: outputBody, manifestPath: append(encoded, '\n')} {
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("preparation created or rewrote %s", strings.TrimPrefix(path, fixture.root+string(filepath.Separator)))
			}
		}
	})
}
