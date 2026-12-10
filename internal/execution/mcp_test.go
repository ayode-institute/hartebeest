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
