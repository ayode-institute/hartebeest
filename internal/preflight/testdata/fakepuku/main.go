// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// fakepuku implements only the deterministic CLI and HTTP surface used by
// preflight tests. Failure and timeout arms are selected with FAKE_PUKU_* names.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "index":
		indexCommand(os.Args[2:])
	case "provider":
		providerCommand(os.Args[2:])
	case "mcp":
		mcpCommand(os.Args[2:])
	default:
		os.Exit(2)
	}
}

func indexCommand(args []string) {
	if len(args) == 0 {
		os.Exit(2)
	}
	root, err := os.Getwd()
	if err != nil {
		os.Exit(1)
	}
	switch args[0] {
	case "status":
		if os.Getenv("FAKE_PUKU_INDEX_STATUS_EXIT") != "" {
			os.Exit(9)
		}
		if os.Getenv("FAKE_PUKU_INDEX_STATUS_HANG") != "" {
			for {
				time.Sleep(time.Second)
			}
		}
		path := indexPath(root)
		commit := ""
		data, readErr := os.ReadFile(path)
		if readErr == nil {
			commit = strings.TrimSpace(string(data))
		}
		status := map[string]any{
			"root":           root,
			"index_path":     path,
			"exists":         readErr == nil,
			"current_commit": commit,
			"dirty":          worktreeDirty(root),
		}
		if err := json.NewEncoder(os.Stdout).Encode(status); err != nil {
			os.Exit(1)
		}
	case "build", "refresh":
		if os.Getenv("FAKE_PUKU_"+strings.ToUpper(args[0])+"_EXIT") != "" {
			os.Exit(9)
		}
		commit := gitOutput(root, "rev-parse", "HEAD")
		if commit == "" {
			os.Exit(1)
		}
		if os.Getenv("FAKE_PUKU_REMAIN_STALE") != "" {
			commit = "stale"
		}
		path := indexPath(root)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			os.Exit(1)
		}
		if err := os.WriteFile(path, []byte(commit+"\n"), 0o600); err != nil {
			os.Exit(1)
		}
	default:
		os.Exit(2)
	}
}

func providerCommand(args []string) {
	if len(args) != 2 || args[0] != "status" || args[1] != "--json" {
		os.Exit(2)
	}
	if os.Getenv("FAKE_PUKU_PROVIDER_EXIT") != "" {
		os.Exit(9)
	}
	fmt.Println(`{"providers":[],"tools":[]}`)
}

func mcpCommand(args []string) {
	flags := flag.NewFlagSet("mcp", flag.ExitOnError)
	worktree := flags.String("worktree", "", "worktree")
	noAutostart := flags.Bool("no-autostart", false, "no autostart")
	listen := flags.String("listen", "", "listen address")
	if err := flags.Parse(args); err != nil || *worktree == "" || !*noAutostart || *listen == "" {
		os.Exit(2)
	}
	if os.Getenv("FAKE_PUKU_MCP_EXIT") != "" {
		os.Exit(9)
	}
	if os.Getenv("FAKE_PUKU_MCP_NO_LISTEN") != "" {
		for {
			time.Sleep(time.Second)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/" {
			http.NotFound(writer, request)
			return
		}
		if request.Method != http.MethodGet {
			writer.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"endpoint":"/mcp"}`))
	})
	mux.HandleFunc("/mcp", func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			writer.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if os.Getenv("FAKE_PUKU_MCP_HANG") != "" {
			<-request.Context().Done()
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","capabilities":{},"serverInfo":{"name":"puku","version":"0.1.0"}}}`))
	})
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		os.Exit(1)
	}
	if err := http.Serve(listener, mux); err != nil {
		os.Exit(1)
	}
}

func indexPath(root string) string {
	home := os.Getenv("PUKU_HOME")
	if home == "" {
		home = filepath.Join(root, ".puku-home")
	}
	digest := sha256.Sum256([]byte(filepath.Clean(root)))
	return filepath.Join(home, "indexes", hex.EncodeToString(digest[:])[:16], "index.json")
}

func worktreeDirty(root string) bool {
	return gitOutput(root, "status", "--porcelain") != ""
}

func gitOutput(root string, args ...string) string {
	command := exec.Command("git", args...)
	command.Dir = root
	output, err := command.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(output))
}
