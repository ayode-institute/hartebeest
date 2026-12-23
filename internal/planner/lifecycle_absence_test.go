// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package planner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/packet"
)

func TestRoutePlanningRunsNoHooks(t *testing.T) {
	root := t.TempDir()
	copyPlannerExamples(t, "../../examples", root)
	configPath := filepath.Join(root, "agents.json")
	machinePath := filepath.Join(root, "machine.json")
	packetDir := filepath.Join(root, "roles", "route-planner")
	manifestPath := filepath.Join(packetDir, packet.ManifestName)
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest packet.Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"environment.sh", "init.sh", "de-init.sh"} {
		body := "printf ran > \"$PWD/lifecycle-ran-" + name + "\"\n"
		if name == "init.sh" {
			body += "exit 3\n"
		}
		if err := os.WriteFile(filepath.Join(packetDir, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(body))
		manifest.Files = append(manifest.Files, packet.File{ID: strings.TrimSuffix(name, ".sh"), Source: "packet", Path: name, SHA256: hex.EncodeToString(sum[:])})
	}
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, append(encoded, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	options := fixture(t, string(routeDocument(t, machinePath, "Resolve the fixture")))
	options.ConfigPath = configPath
	options.MachinePath = machinePath
	options.Cwd = work
	options.Prompt = "Resolve the fixture"
	outcome, err := Plan(context.Background(), options)
	if err != nil || outcome.Refusal != nil || outcome.Route == nil {
		t.Fatalf("Plan = %+v refusal=%+v, %v", outcome, outcome.Refusal, err)
	}
	for _, name := range []string{"environment.sh", "init.sh", "de-init.sh"} {
		if _, err := os.Stat(filepath.Join(work, "lifecycle-ran-"+name)); !os.IsNotExist(err) {
			t.Errorf("planning ran %s: %v", name, err)
		}
	}
	if err := filepath.Walk(outcome.RunDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), "lifecycle") {
			t.Errorf("%s contains lifecycle", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func copyPlannerExamples(t *testing.T, source, destination string) {
	t.Helper()
	if err := filepath.Walk(source, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	}); err != nil {
		t.Fatal(err)
	}
}
