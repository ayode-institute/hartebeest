// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

func resolvePuku() (string, error) {
	if puku := os.Getenv("PUKU_BIN"); puku != "" {
		return puku, nil
	}
	puku, err := exec.LookPath("puku")
	if err != nil {
		return "", errors.New("puku not found on PATH and PUKU_BIN is unset")
	}
	return puku, nil
}

func resolveRoot() (string, error) {
	output, err := exec.Command("git", "-C", ".", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", fmt.Errorf("determine worktree root: %w", err)
	}
	return strings.TrimSpace(string(output)), nil
}

func serverArgs(root string, extra []string) []string {
	args := []string{"mcp", "--worktree", root, "--no-autostart"}
	return append(args, extra...)
}

func main() {
	puku, err := resolvePuku()
	if err == nil {
		var root string
		root, err = resolveRoot()
		if err == nil {
			err = syscall.Exec(puku, append([]string{puku}, serverArgs(root, os.Args[1:])...), os.Environ())
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "puku-mcp: %v\n", err)
		os.Exit(1)
	}
}
