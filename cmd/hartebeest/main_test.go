// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/execution"
	"github.com/ayode-institute/hartebeest/internal/registry"
	"github.com/ayode-institute/hartebeest/internal/runtimeconfig"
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

// A resume launches the plan's programs, and an explicit flag still wins: an
// operator resuming against a replacement runtime must be able to say so, and a
// flag left out must not silently fall back to the PATH.
func TestResumeUsesThePlansRecordedPrograms(t *testing.T) {
	recorded := execution.LaunchRecord{
		OpenCode: "/usr/local/bin/opencode", Blesbok: "/opt/blesbok",
		ProviderID: "modelrouter", Report: "/state/report.json",
	}
	flags := launchSelection{openCode: "opencode", blesbok: "blesbok", provider: "blesbok", report: ""}

	got := withRecorded(flags, map[string]bool{}, recorded)
	if got.openCode != recorded.OpenCode || got.blesbok != recorded.Blesbok ||
		got.provider != recorded.ProviderID || got.report != recorded.Report {
		t.Fatalf("a resume ignored the plan's record: %+v", got)
	}

	given := withRecorded(flags, map[string]bool{"opencode": true, "blesbok": true, "provider-id": true}, recorded)
	if given.openCode != "opencode" || given.blesbok != "blesbok" || given.provider != "blesbok" {
		t.Fatalf("an explicit flag was overridden by the record: %+v", given)
	}
	if given.report != recorded.Report {
		t.Fatalf("a flag left out lost the plan's record: %+v", given)
	}
}

// The programs a launch hands to Klipspringer belong to Hartebeest's host
// policy, not to whichever process started Hartebeest. An explicit flag still
// wins, and an absent policy entry leaves the built-in name.
func TestLaunchDefaultsComeFromTheRuntimePolicy(t *testing.T) {
	binaries := runtimeconfig.Binaries{Blesbok: "/opt/blesbok", Opencode: "/opt/opencode"}
	flags := launchSelection{openCode: "opencode", blesbok: "blesbok"}

	fromPolicy := launchDefaults(flags, map[string]bool{}, binaries)
	if fromPolicy.blesbok != binaries.Blesbok || fromPolicy.openCode != binaries.Opencode {
		t.Fatalf("the runtime policy was ignored: %+v", fromPolicy)
	}

	given := launchDefaults(flags, map[string]bool{"blesbok": true, "opencode": true}, binaries)
	if given.blesbok != "blesbok" || given.openCode != "opencode" {
		t.Fatalf("an explicit flag was overridden by the policy: %+v", given)
	}

	bare := launchDefaults(flags, map[string]bool{}, runtimeconfig.Binaries{})
	if bare.blesbok != "blesbok" || bare.openCode != "opencode" {
		t.Fatalf("an empty policy changed the built-in names: %+v", bare)
	}
}

// A resume still runs the plan's recorded programs even when the host policy
// names different ones: the plan was validated against that runtime.
func TestRecordedProgramsOutrankTheRuntimePolicy(t *testing.T) {
	recorded := execution.LaunchRecord{OpenCode: "/plan/opencode", Blesbok: "/plan/blesbok"}
	selection := launchDefaults(launchSelection{openCode: "opencode", blesbok: "blesbok"},
		map[string]bool{}, runtimeconfig.Binaries{Blesbok: "/host/blesbok", Opencode: "/host/opencode"})
	got := withRecorded(selection, map[string]bool{}, recorded)
	if got.openCode != recorded.OpenCode || got.blesbok != recorded.Blesbok {
		t.Fatalf("the runtime policy displaced the plan's record: %+v", got)
	}
}

// The fleet's storage root is absolute by contract; a relative one would land
// the issue tree wherever the process happened to stand.
func TestStorageRootMustBeAbsolute(t *testing.T) {
	var stdout, stderr strings.Builder
	base := []string{
		"--config", "/config.json", "--machine", "/machine.json", "--cwd", "/tmp",
		"--state-root", "/state", "--sassaby-root", "/mount", "--planning-issue", "owner/project#1",
		"--prompt", "Resolve the issue", "--storage-root", "relative/eland",
	}
	if err := run(append([]string{"plan"}, base...), &stdout, &stderr); err == nil {
		t.Fatal("plan accepted a relative storage root")
	}
	if err := run([]string{"status", "--run", "/run", "--storage-root", "relative/eland"}, &stdout, &stderr); err == nil {
		t.Fatal("status accepted a relative storage root")
	}
	if err := run([]string{"run", "--route", "/run/route.accepted.json", "--accept", "evidence", "--storage-root", "relative/eland"}, &stdout, &stderr); err == nil {
		t.Fatal("run accepted a relative storage root")
	}
}

// Planning has no address of its own, so the operator must name the issue whose
// leaf receives the planner's logs. The leaf is computed by the registry's one
// address function and created before any launch.
func TestResolvePlanningLeaf(t *testing.T) {
	root := t.TempDir()
	leaf, ref, err := resolvePlanningLeaf(root, "owner/project#7")
	if err != nil {
		t.Fatalf("a planning issue was refused: %v", err)
	}
	if ref != "owner/project#7" {
		t.Fatalf("planning ref = %q", ref)
	}
	want, err := registry.Leaf(root, "project", 7)
	if err != nil {
		t.Fatal(err)
	}
	if leaf != want {
		t.Fatalf("leaf = %q, want %q", leaf, want)
	}
	if info, err := os.Stat(leaf); err != nil || !info.IsDir() {
		t.Fatalf("the planning leaf was not created: %v", err)
	}
	for _, raw := range []string{"", "project", "#7", "project#", "project#0", "project#abc", "project#7", "owner/project#100000000"} {
		if _, _, err := resolvePlanningLeaf(root, raw); err == nil {
			t.Fatalf("planning issue %q was accepted", raw)
		}
	}
}

// The run context treats both SIGINT and SIGTERM as a stop. Execution is entered
// under this context, so its deferred release runs before the process exits.
func TestRunContextStopsOnInterruptAndTerminate(t *testing.T) {
	for _, signal := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(signal.String(), func(t *testing.T) {
			ctx, stop := runContext()
			defer stop()
			if err := syscall.Kill(os.Getpid(), signal); err != nil {
				t.Fatalf("send %s: %v", signal, err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
				t.Fatalf("%s did not cancel the run context", signal)
			}
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("%s context error = %v, want canceled", signal, ctx.Err())
			}
		})
	}
}
