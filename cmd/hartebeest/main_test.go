// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// `make build` and install.sh stamp the Git tag into main.version with
// `-ldflags "-X main.version=…"`. A constant, or a renamed variable, cannot be
// stamped and would silently report the development string in a release.
func TestVersionDefaultIsStampable(t *testing.T) {
	if version != "0.1.0-dev" {
		t.Fatalf("unstamped default changed: %q (build paths stamp main.version)", version)
	}
}

func TestProjectionCommandWritesTheSiblingSafeView(t *testing.T) {
	var stdout, stderr strings.Builder
	if err := run([]string{"projection", "--config", "../../examples/agents.json"}, &stdout, &stderr); err != nil {
		t.Fatalf("projection: %v", err)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(stdout.String()), &document); err != nil {
		t.Fatal(err)
	}
	if len(document) != 2 || document["providers"] == nil || document["agents"] == nil {
		t.Fatalf("projection carries %v", document)
	}
}

// A machine's `requires` names a probe, and a probe this binary does not
// implement is a precondition nothing can decide. The registry is published so
// a repository guard can refuse such a machine before a run starts.
func TestMachineChecksListsTheProbeRegistry(t *testing.T) {
	var stdout, stderr strings.Builder
	if err := run([]string{"machine", "checks"}, &stdout, &stderr); err != nil {
		t.Fatalf("machine checks: %v", err)
	}
	for _, want := range []string{"checkout-present", "checkout-clean", "plan-approved"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("registry does not name %q:\n%s", want, stdout.String())
		}
	}
}

func TestVersionCommand(t *testing.T) {
	var stdout, stderr strings.Builder
	if err := run([]string{"version"}, &stdout, &stderr); err != nil {
		t.Fatalf("version: %v", err)
	}
	if got, want := stdout.String(), "hartebeest "+version+"\n"; got != want {
		t.Fatalf("version stdout = %q, want %q", got, want)
	}
	if stderr.String() != "" {
		t.Fatalf("version stderr = %q, want empty", stderr.String())
	}
}
