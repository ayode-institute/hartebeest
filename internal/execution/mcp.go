// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ayode-institute/hartebeest/internal/config"
)

// worktreeMCP is the declaration one step hands to Klipspringer: the servers the
// route named, each resolved to the build and launch specification the
// configuration holds. The route names servers; this file names commands.
type worktreeMCP struct {
	Servers []worktreeMCPServer `json:"servers"`
}

// worktreeMCPServer is one declared server, as Klipspringer needs it.
type worktreeMCPServer struct {
	Name  string   `json:"name"`
	Path  string   `json:"path"`
	Build []string `json:"build"`
	Args  []string `json:"args,omitempty"`
	Ready string   `json:"ready,omitempty"`
}

// writeWorktreeMCP writes the step's MCP declaration into the step's instance
// directory. It refuses a name the configuration does not define: the route was
// validated against the permitted subset, and a mismatch here means the two
// documents disagree, not that the step may launch anything.
func writeWorktreeMCP(path string, declared []string, known map[string]config.MCPServer) error {
	if len(declared) == 0 {
		return nil
	}
	document := worktreeMCP{Servers: make([]worktreeMCPServer, 0, len(declared))}
	for _, name := range declared {
		spec, ok := known[name]
		if !ok {
			return fmt.Errorf("state declares MCP server %q, which the configuration does not define", name)
		}
		document.Servers = append(document.Servers, worktreeMCPServer{
			Name: name, Path: spec.Path, Build: spec.Build, Args: spec.Args, Ready: spec.Ready,
		})
	}
	body, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, append(body, '\n'), 0o600)
}
