// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestServerArgs(t *testing.T) {
	got := serverArgs("/work/tree", []string{"--listen", "127.0.0.1:9000"})
	want := []string{"mcp", "--worktree", "/work/tree", "--no-autostart", "--listen", "127.0.0.1:9000"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("serverArgs() = %q, want %q", got, want)
	}
}

func TestResolvePukuHonoursEnv(t *testing.T) {
	t.Setenv("PUKU_BIN", "/opt/puku")
	got, err := resolvePuku()
	if err != nil {
		t.Fatalf("resolvePuku() with PUKU_BIN: %v", err)
	}
	if got != "/opt/puku" {
		t.Fatalf("resolvePuku() = %q, want /opt/puku", got)
	}

	t.Setenv("PUKU_BIN", "")
	t.Setenv("PATH", "")
	_, err = resolvePuku()
	if err == nil || !strings.Contains(err.Error(), "PUKU_BIN") {
		t.Fatalf("resolvePuku() without puku = %v, want error naming PUKU_BIN", err)
	}
}
