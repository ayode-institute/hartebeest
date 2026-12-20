// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package announcement

import (
	"os"
	"path/filepath"
	"testing"
)

func fixture(t *testing.T, enabled bool, provider, hook string) string {
	t.Helper()
	root := t.TempDir()
	board := filepath.Join(root, ".agents", "board")
	if err := os.MkdirAll(board, 0o755); err != nil {
		t.Fatal(err)
	}
	mapBody := `{"version":1,"enabled":` + map[bool]string{true: "true", false: "false"}[enabled] + ``
	if provider != "" {
		mapBody += `,"provider":"` + provider + `"`
	}
	if hook != "" {
		mapBody += `,"hook":{"program":"` + hook + `","timeoutSeconds":45}`
	}
	mapBody += `}`
	if err := os.WriteFile(filepath.Join(board, "transition-map.json"), []byte(mapBody), 0o644); err != nil {
		t.Fatal(err)
	}
	hookPath := filepath.Join(board, "enqueue-transition.sh")
	if err := os.WriteFile(hookPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestLoadDisabledReturnsNoAnnouncement(t *testing.T) {
	root := fixture(t, false, "github", "")
	got, err := Load(root, "ayode-institute/oribi#14")
	if err != nil || got != nil {
		t.Fatalf("Load = %#v, %v; want nil, nil", got, err)
	}
}

func TestLoadEnabledFreezesProviderLocatorAndDigest(t *testing.T) {
	root := fixture(t, true, "github", ".agents/board/enqueue-transition.sh")
	got, err := Load(root, "ayode-institute/oribi#14")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("Load returned no announcement")
	}
	if got.Provider != "github" || got.Locator != "ayode-institute/oribi#14" || got.TimeoutSeconds != 45 {
		t.Fatalf("announcement = %#v", got)
	}
	if got.ProgramSHA256 == "" || len(got.ProgramSHA256) != 64 {
		t.Fatalf("digest = %q", got.ProgramSHA256)
	}
	if err := got.Verify(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadDefaultsProviderAndHook(t *testing.T) {
	root := fixture(t, true, "", "")
	got, err := Load(root, "group/project!14")
	if err != nil {
		t.Fatal(err)
	}
	if got.Provider != DefaultProvider || got.TimeoutSeconds != DefaultTimeoutSeconds {
		t.Fatalf("announcement = %#v", got)
	}
	if filepath.Base(got.Program) != "enqueue-transition.sh" {
		t.Fatalf("program = %q", got.Program)
	}
}

func TestLoadRefusesEnabledWithoutLocator(t *testing.T) {
	root := fixture(t, true, "gitlab", "")
	if _, err := Load(root, ""); err == nil {
		t.Fatal("enabled board without a locator was accepted")
	}
}

func TestLoadRefusesMissingHook(t *testing.T) {
	root := fixture(t, true, "github", "missing.sh")
	if _, err := Load(root, "o/r#1"); err == nil {
		t.Fatal("missing hook was accepted")
	}
}

func TestVerifyRefusesChangedHook(t *testing.T) {
	root := fixture(t, true, "github", "")
	got, err := Load(root, "o/r#1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(got.Program, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := got.Verify(); err == nil {
		t.Fatal("a changed hook verified")
	}
}
