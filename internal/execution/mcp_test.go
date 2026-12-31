// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/config"
)

// The declaration names the servers and resolves each to the configuration's
// build and launch specification: a route names servers, never commands.
func TestWriteWorktreeMCPResolvesTheConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.worktree.json")
	known := map[string]config.MCPServer{
		"api-check": {Path: "tools/api-check", Build: []string{"go", "build", "."}, Args: []string{"--mcp"}, Ready: "/"},
	}
	if err := writeWorktreeMCP(path, []string{"api-check"}, known); err != nil {
		t.Fatalf("write: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var document worktreeMCP
	if err := json.Unmarshal(body, &document); err != nil {
		t.Fatal(err)
	}
	if len(document.Servers) != 1 {
		t.Fatalf("declaration = %+v", document)
	}
	server := document.Servers[0]
	if server.Name != "api-check" || server.Path != "tools/api-check" || strings.Join(server.Build, " ") != "go build ." {
		t.Fatalf("server = %+v", server)
	}
}

// A name the configuration does not define is refused: the two documents
// disagree, and a step may not launch what it named but the configuration never
// described.
func TestWriteWorktreeMCPRefusesAnUnknownServer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.worktree.json")
	if err := writeWorktreeMCP(path, []string{"missing"}, map[string]config.MCPServer{}); err == nil ||
		!strings.Contains(err.Error(), "does not define") {
		t.Fatalf("write = %v, want a refusal", err)
	}
}

func TestWriteMCPAllowlistCarriesTheSelectedRolePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "step", "mcp.allowlist.json")
	permissions := []config.MCPPermission{
		{Server: "ops-console", AllowedTools: []string{"build_stacks"}},
		{Server: "puku", AllowedTools: []string{"*"}},
	}
	if err := writeMCPAllowlist(path, "agent-builder", permissions); err != nil {
		t.Fatalf("write: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var document mcpAllowlistDocument
	if err := json.Unmarshal(body, &document); err != nil {
		t.Fatal(err)
	}
	if document.Version != 1 || document.Role != "agent-builder" || len(document.Allow) != 2 ||
		document.Allow[0].Server != "ops-console" || strings.Join(document.Allow[0].AllowedTools, ",") != "build_stacks" ||
		document.Allow[1].Server != "puku" || strings.Join(document.Allow[1].AllowedTools, ",") != "*" {
		t.Fatalf("allowlist document = %+v", document)
	}
	// The written permissions are a copy, not a view of the configuration.
	permissions[0].AllowedTools[0] = "changed"
	bodyAfter, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(bodyAfter) != string(body) {
		t.Fatal("mutating the configuration input changed the written allowlist")
	}
	emptyPath := filepath.Join(t.TempDir(), "empty.json")
	if err := writeMCPAllowlist(emptyPath, "agent-archivist", nil); err != nil {
		t.Fatalf("empty allowlist: %v", err)
	}
	emptyBody, err := os.ReadFile(emptyPath)
	if err != nil {
		t.Fatal(err)
	}
	var emptyDocument mcpAllowlistDocument
	if err := json.Unmarshal(emptyBody, &emptyDocument); err != nil {
		t.Fatal(err)
	}
	if emptyDocument.Role != "agent-archivist" || emptyDocument.Allow == nil || len(emptyDocument.Allow) != 0 {
		t.Fatalf("empty allowlist document = %+v", emptyDocument)
	}
	if err := writeMCPAllowlist("", "agent-archivist", nil); err == nil {
		t.Fatal("empty path was accepted")
	}
	if err := writeMCPAllowlist(filepath.Join(t.TempDir(), "role.json"), "", nil); err == nil {
		t.Fatal("empty role was accepted")
	}
}

func TestValidateMCPAllowlistCoverageRefusesUndeclaredTools(t *testing.T) {
	permissions := []config.MCPPermission{
		{Server: "ops-console", AllowedTools: []string{"build_stacks"}},
	}
	if err := validateMCPAllowlistCoverage(nil, permissions); err != nil {
		t.Fatalf("no declared servers: %v", err)
	}
	if err := validateMCPAllowlistCoverage([]string{"ops-console"}, permissions); err != nil {
		t.Fatalf("covered declaration: %v", err)
	}
	if err := validateMCPAllowlistCoverage([]string{"ops-console", "puku"}, permissions); err == nil ||
		!strings.Contains(err.Error(), "puku") {
		t.Fatalf("missing puku allowance = %v, want refusal naming the server", err)
	}
	empty := []config.MCPPermission{{Server: "ops-console"}}
	if err := validateMCPAllowlistCoverage([]string{"ops-console"}, empty); err == nil ||
		!strings.Contains(err.Error(), "ops-console") {
		t.Fatalf("empty tools allowance = %v, want refusal naming the server", err)
	}
}
