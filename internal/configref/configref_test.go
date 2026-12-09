// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package configref

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeReferenceFile(t *testing.T, root, name, body string) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestResolveReadsTheReferencedValue(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	path := writeReferenceFile(t, base, "eland/registry.json", `{"registryDirectory":"/home/u/eland/registry","nested":{"value":"/x"}}`)
	if got, err := Resolve("${" + path + ":registryDirectory}"); err != nil || got != "/home/u/eland/registry" {
		t.Fatalf("resolved = %q err = %v", got, err)
	}
	if got, err := Resolve("${" + path + ":nested.value}"); err != nil || got != "/x" {
		t.Fatalf("nested resolved = %q err = %v", got, err)
	}
	if got, err := Resolve("plain"); err != nil || got != "plain" {
		t.Fatalf("plain = %q err = %v", got, err)
	}
}

func TestResolveRefusesMissingOutsideAndNonString(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	path := writeReferenceFile(t, base, "eland/registry.json", `{"registryDirectory":"/home/u/eland/registry","number":3}`)
	if _, err := Resolve("${" + path + ":missing}"); err == nil {
		t.Fatal("a missing key was accepted")
	}
	if _, err := Resolve("${" + path + ":number}"); err == nil {
		t.Fatal("a non-string value was accepted")
	}
	if _, err := Resolve("${/etc/passwd:root}"); err == nil {
		t.Fatal("a file outside the configuration directories was accepted")
	}
}

func TestResolveRefusesACycle(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	a := writeReferenceFile(t, base, "a.json", "")
	b := writeReferenceFile(t, base, "b.json", "")
	writeReferenceFile(t, base, "a.json", `{"value":"${`+b+`:value}"}`)
	writeReferenceFile(t, base, "b.json", `{"value":"${`+a+`:value}"}`)
	if _, err := Resolve("${" + a + ":value}"); err == nil || !strings.Contains(err.Error(), "hops") {
		t.Fatalf("err = %v", err)
	}
}
