// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package runtimeconfig

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadLocalResolvesTheRegistryReference(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	registry := filepath.Join(base, "eland", "registry.json")
	if err := os.MkdirAll(filepath.Dir(registry), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(registry, []byte(`{"version":1,"registryDirectory":"/home/u/eland/registry"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(base, "hartebeest.json")
	body := `{"version":1,"registryDirectory":"${` + registry + `:registryDirectory}"}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := LoadLocal(path)
	if err != nil {
		t.Fatal(err)
	}
	if config.RegistryDirectory != "/home/u/eland/registry" {
		t.Fatalf("registryDirectory = %q", config.RegistryDirectory)
	}
}

func TestLoadLocalAbsentIsEmpty(t *testing.T) {
	config, err := LoadLocal(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil || config.RegistryDirectory != "" {
		t.Fatalf("config = %+v err = %v", config, err)
	}
}

func TestLocalPathsUseHartebeestConfigDirectory(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	if got, want := DefaultLocalPath(), filepath.Join(base, "hartebeest", "config.json"); got != want {
		t.Fatalf("DefaultLocalPath = %q, want %q", got, want)
	}
	if got, want := LegacyLocalPath(), filepath.Join(base, "hartebeest.json"); got != want {
		t.Fatalf("LegacyLocalPath = %q, want %q", got, want)
	}
}

func TestResolveLocalPathPrefersStandardAndFallsBackToLegacy(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	legacy := filepath.Join(base, "hartebeest.json")
	if err := os.WriteFile(legacy, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if path, isLegacy := ResolveLocalPath(""); path != legacy || !isLegacy {
		t.Fatalf("legacy resolution = %q legacy=%t", path, isLegacy)
	}
	canonical := filepath.Join(base, "hartebeest", "config.json")
	if err := os.MkdirAll(filepath.Dir(canonical), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(canonical, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if path, isLegacy := ResolveLocalPath(""); path != canonical || isLegacy {
		t.Fatalf("canonical resolution = %q legacy=%t", path, isLegacy)
	}
	override := filepath.Join(t.TempDir(), "override.json")
	if path, isLegacy := ResolveLocalPath(" " + override + " "); path != override || isLegacy {
		t.Fatalf("override resolution = %q legacy=%t", path, isLegacy)
	}
}
