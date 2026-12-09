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
