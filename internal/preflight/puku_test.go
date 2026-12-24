// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package preflight

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestMissingPuku(t *testing.T) {
	fixture := newPreflightTestFixture(t)
	fixture.options.PukuBin = filepath.Join(t.TempDir(), "missing-puku")
	_, err := Prepare(context.Background(), fixture.options)
	requirePreflightRule(t, err, "P4")
}

func TestStaleIndexRefreshesOnce(t *testing.T) {
	fixture := newPreflightTestFixture(t)
	first := prepareTestFixture(t, fixture)
	writeTestFile(t, first.Record.Puku.IndexPath, []byte("stale\n"), 0o600)
	fixture.options.RunID = "run-2"
	second := prepareTestFixture(t, fixture)
	if !second.Record.Puku.Refreshed || second.Record.Puku.Built || commandCount(second.Record, "index refresh") != 1 {
		t.Fatalf("stale index preparation = %+v, commands = %+v", second.Record.Puku, second.Record.Commands)
	}
	if second.Record.Puku.IndexCommit != second.Record.Head {
		t.Fatalf("refreshed index commit = %q, want %q", second.Record.Puku.IndexCommit, second.Record.Head)
	}
}

func TestStillStaleIndexRefuses(t *testing.T) {
	fixture := newPreflightTestFixture(t)
	first := prepareTestFixture(t, fixture)
	writeTestFile(t, first.Record.Puku.IndexPath, []byte("stale\n"), 0o600)
	t.Setenv("FAKE_PUKU_REMAIN_STALE", "1")
	fixture.options.RunID = "run-2"
	_, err := Prepare(context.Background(), fixture.options)
	requirePreflightRule(t, err, "P4")
}

func TestStackGraphBuildRefusal(t *testing.T) {
	fixture := newPreflightTestFixture(t)
	writeTestScript(t, fixture.root, filepath.Join("tools", "stack-graph", "make.sh"), "#!/bin/sh\nexit 0\n")
	_, err := Prepare(context.Background(), fixture.options)
	requirePreflightRule(t, err, "P5")
}

func TestMCPPathEscapeRefuses(t *testing.T) {
	fixture := newPreflightTestFixture(t)
	outside := filepath.Join(t.TempDir(), "server")
	writeTestFile(t, outside, []byte("fixture\n"), 0o600)
	fixture.options.MCPNames = []string{"puku"}
	fixture.options.MCPServers = map[string]MCPServer{"puku": {Path: outside}}
	_, err := Prepare(context.Background(), fixture.options)
	requirePreflightRule(t, err, "P8")
}

func TestPukuMCPTimeoutRefuses(t *testing.T) {
	t.Run("ready", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		writeTestFile(t, filepath.Join(fixture.root, "mcp-server"), []byte("fixture\n"), 0o600)
		fixture.options.MCPNames = []string{"puku"}
		fixture.options.MCPServers = map[string]MCPServer{"puku": {Path: "mcp-server"}}
		preparation := prepareTestFixture(t, fixture)
		if len(preparation.Record.MCP.Servers) != 1 || preparation.Record.MCP.Servers[0].Status != "ready" || preparation.Record.MCP.Servers[0].Version != "0.1.0" {
			t.Fatalf("MCP readiness = %+v", preparation.Record.MCP)
		}
	})
	t.Run("no listener before deadline", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		writeTestFile(t, filepath.Join(fixture.root, "mcp-server"), []byte("fixture\n"), 0o600)
		fixture.options.MCPNames = []string{"puku"}
		fixture.options.MCPServers = map[string]MCPServer{"puku": {Path: "mcp-server"}}
		fixture.options.Timeouts.MCP = 50 * time.Millisecond
		t.Setenv("FAKE_PUKU_MCP_NO_LISTEN", "1")
		_, err := Prepare(context.Background(), fixture.options)
		requirePreflightRule(t, err, "P8")
	})
}
