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

func TestRuntimePathsUseHartebeestConfigDirectory(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	if got, want := DefaultPath(), filepath.Join(base, "hartebeest", "runtime.json"); got != want {
		t.Fatalf("DefaultPath = %q, want %q", got, want)
	}
	if got, want := LegacyPath(), filepath.Join(base, "eland", "runtime.json"); got != want {
		t.Fatalf("LegacyPath = %q, want %q", got, want)
	}
}

func TestResolveRuntimePathPrefersStandardAndFallsBackToLegacy(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	legacy := filepath.Join(base, "eland", "runtime.json")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if path, isLegacy := ResolvePath(""); path != legacy || !isLegacy {
		t.Fatalf("legacy resolution = %q legacy=%t", path, isLegacy)
	}
	canonical := filepath.Join(base, "hartebeest", "runtime.json")
	if err := os.MkdirAll(filepath.Dir(canonical), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(canonical, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if path, isLegacy := ResolvePath(""); path != canonical || isLegacy {
		t.Fatalf("canonical resolution = %q legacy=%t", path, isLegacy)
	}
	override := filepath.Join(t.TempDir(), "override.json")
	if path, isLegacy := ResolvePath(" " + override + " "); path != override || isLegacy {
		t.Fatalf("override resolution = %q legacy=%t", path, isLegacy)
	}
}

func TestLoadAbsentIsEmptyPolicy(t *testing.T) {
	config, err := Load(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatal(err)
	}
	if config.TmpRoot != "" || len(config.ChildEnvironment) != 0 {
		t.Fatalf("config = %+v", config)
	}
}

func TestLoadEncodesTheLocalPolicy(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "runtime.json")
	body := `{
  "version": 1,
  "tmpRoot": "/var/tmp/eland",
  "binaries": {"klipspringer": "` + executable + `", "blesbok": "` + executable + `", "opencode": "` + executable + `"},
  "childEnvironment": [
    {"name": "GOTMPDIR", "mode": "replace", "value": "/home/u/.cache/gotmp"},
    {"name": "PATH", "mode": "prepend", "value": "/worktree/bin"},
    {"name": "DROP", "mode": "unset"}
  ]
}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if config.TmpRoot != "/var/tmp/eland" {
		t.Fatalf("tmpRoot = %q", config.TmpRoot)
	}
	if config.Binaries.Klipspringer != executable || config.Binaries.Blesbok != executable || config.Binaries.Opencode != executable {
		t.Fatalf("binaries = %+v", config.Binaries)
	}
	encoded := config.Encoded()
	want := []string{
		"GOTMPDIR=replace:/home/u/.cache/gotmp",
		"PATH=prepend:/worktree/bin",
		"DROP=unset",
	}
	if len(encoded) != len(want) {
		t.Fatalf("encoded = %v", encoded)
	}
	for index := range want {
		if encoded[index] != want[index] {
			t.Fatalf("encoded[%d] = %q, want %q", index, encoded[index], want[index])
		}
	}
}

func TestLoadRefusesAMalformedPolicy(t *testing.T) {
	notExecutable := filepath.Join(t.TempDir(), "not-executable")
	if err := os.WriteFile(notExecutable, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"version":               `{"version": 2}`,
		"relative root":         `{"version": 1, "tmpRoot": "tmp"}`,
		"bad name":              `{"version": 1, "childEnvironment": [{"name": "lower", "mode": "replace", "value": "x"}]}`,
		"bad mode":              `{"version": 1, "childEnvironment": [{"name": "OK", "mode": "merge", "value": "x"}]}`,
		"no value":              `{"version": 1, "childEnvironment": [{"name": "OK", "mode": "replace"}]}`,
		"unknown field":         `{"version": 1, "extra": true}`,
		"relative binary":       `{"version": 1, "binaries": {"blesbok": "bin/blesbok"}}`,
		"missing binary":        `{"version": 1, "binaries": {"blesbok": "/does/not/exist"}}`,
		"exec bit unset":        `{"version": 1, "binaries": {"opencode": "` + notExecutable + `"}}`,
		"unknown binary":        `{"version": 1, "binaries": {"hartebeest": "/bin/true"}}`,
		"relative klipspringer": `{"version": 1, "binaries": {"klipspringer": "klipspringer"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "runtime.json")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path); err == nil {
				t.Fatalf("%s was accepted", name)
			}
		})
	}
}
