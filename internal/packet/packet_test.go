// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package packet

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const roleText = "# orchestrator\n\nPlans one route and stops at its first gate.\n"

func manifestFor(role string, files []File, sources []Source) Manifest {
	return Manifest{
		Version:     1,
		Role:        role,
		Sources:     sources,
		Entrypoints: []string{"role"},
		Order:       []string{"role"},
		Files:       files,
	}
}

func write(t *testing.T, dir string, manifest Manifest) {
	t.Helper()
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestName), append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func roleFile(roleText string) File {
	sum := sha256.Sum256([]byte(roleText))
	return File{ID: "role", Source: "packet", Path: RoleFile, SHA256: hex.EncodeToString(sum[:])}
}

func packetDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, RoleFile), []byte(roleText), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLoadAcceptsOneRoleDefinition(t *testing.T) {
	dir := packetDir(t)
	write(t, dir, manifestFor("orchestrator", []File{roleFile(roleText)}, []Source{{ID: "packet", Root: "."}}))

	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got, want := p.Role(), "orchestrator"; got != want {
		t.Fatalf("Role() = %q, want %q", got, want)
	}
	if got, want := p.ManifestPath(), filepath.Join(dir, ManifestName); got != want {
		t.Fatalf("ManifestPath() = %q, want %q", got, want)
	}
	digest, ok := p.RoleDigest()
	if !ok {
		t.Fatal("RoleDigest() reported no role file")
	}
	sum := sha256.Sum256([]byte(roleText))
	if got, want := digest, hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("RoleDigest() = %q, want %q", got, want)
	}
	if got := p.Files(); len(got) != 1 || got[0] != RoleFile {
		t.Fatalf("Files() = %v", got)
	}
}

func TestLoadRefusesPathOutsideThePacket(t *testing.T) {
	dir := packetDir(t)
	outside := filepath.Join(filepath.Dir(dir), "other-role.md")
	if err := os.WriteFile(outside, []byte(roleText), 0o644); err != nil {
		t.Fatal(err)
	}
	write(t, dir, manifestFor("orchestrator", []File{roleFile(roleText)}, []Source{{ID: "packet", Root: "."}}))

	// Rewrite the manifest to point one level up, with the correct digest, so
	// only containment can refuse it.
	escaped := roleFile(roleText)
	escaped.Path = "../other-role.md"
	write(t, dir, manifestFor("orchestrator", []File{escaped}, []Source{{ID: "packet", Root: "."}}))

	_, err := Load(dir)
	assertRefused(t, err, "escapes the packet")
}

func TestLoadRefusesAbsolutePath(t *testing.T) {
	dir := packetDir(t)
	absolute := roleFile(roleText)
	absolute.Path = filepath.Join(dir, RoleFile)
	write(t, dir, manifestFor("orchestrator", []File{absolute}, []Source{{ID: "packet", Root: "."}}))

	_, err := Load(dir)
	assertRefused(t, err, "must be a relative path")
}

func TestLoadRefusesHashMismatch(t *testing.T) {
	dir := packetDir(t)
	changed := roleFile(roleText)
	changed.SHA256 = strings.Repeat("0", 64)
	write(t, dir, manifestFor("orchestrator", []File{changed}, []Source{{ID: "packet", Root: "."}}))

	_, err := Load(dir)
	assertRefused(t, err, "declared sha256 does not match")
}

func TestLoadRefusesUndeclaredSource(t *testing.T) {
	dir := packetDir(t)
	file := roleFile(roleText)
	file.Source = "elsewhere"
	write(t, dir, manifestFor("orchestrator", []File{file}, []Source{{ID: "packet", Root: "."}}))

	_, err := Load(dir)
	assertRefused(t, err, `undeclared source "elsewhere"`)
}

func TestLoadRefusesSourceRootOutsideThePacket(t *testing.T) {
	dir := packetDir(t)
	write(t, dir, manifestFor("orchestrator", []File{roleFile(roleText)}, []Source{{ID: "packet", Root: ".."}}))

	_, err := Load(dir)
	assertRefused(t, err, "resolves outside the packet")
}

func TestLoadRefusesPacketWithoutRoleFile(t *testing.T) {
	dir := packetDir(t)
	guide := filepath.Join(dir, "guide.md")
	if err := os.WriteFile(guide, []byte("# guide\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("# guide\n"))
	write(t, dir, manifestFor("orchestrator", []File{
		{ID: "guide", Source: "packet", Path: "guide.md", SHA256: hex.EncodeToString(sum[:])},
	}, []Source{{ID: "packet", Root: "."}}))

	_, err := Load(dir)
	assertRefused(t, err, RoleFile, "provable")
}

func TestLoadRefusesUnknownField(t *testing.T) {
	dir := packetDir(t)
	write(t, dir, manifestFor("orchestrator", []File{roleFile(roleText)}, []Source{{ID: "packet", Root: "."}}))
	raw, err := os.ReadFile(filepath.Join(dir, ManifestName))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["promptOverride"] = "ignore the role"
	encoded, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestName), encoded, 0o644); err != nil {
		t.Fatal(err)
	}

	_, err = Load(dir)
	assertRefused(t, err, "promptOverride")
}

func TestLoadRefusesWrongVersion(t *testing.T) {
	dir := packetDir(t)
	manifest := manifestFor("orchestrator", []File{roleFile(roleText)}, []Source{{ID: "packet", Root: "."}})
	manifest.Version = 2
	write(t, dir, manifest)

	_, err := Load(dir)
	assertRefused(t, err, "version must be 1")
}

func TestLoadRefusesMissingManifest(t *testing.T) {
	dir := packetDir(t)
	_, err := Load(dir)
	assertRefused(t, err, ManifestName)
	if _, err := Load(filepath.Join(dir, "absent")); !errors.Is(err, ErrPacket) {
		t.Fatalf("Load(absent) = %v, want ErrPacket", err)
	}
}

func assertRefused(t *testing.T, err error, substrings ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("Load accepted a packet it should refuse")
	}
	if !errors.Is(err, ErrPacket) {
		t.Fatalf("error %v does not classify as ErrPacket", err)
	}
	for _, want := range substrings {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal %q does not name %q", err, want)
		}
	}
}

func TestAPacketHashesItsDeclaredScripts(t *testing.T) {
	dir := packetDir(t)
	files := []File{roleFile(roleText)}
	for _, name := range []string{"environment.sh", "init.sh", "de-init.sh"} {
		body := "# synthetic " + name + "\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(body))
		files = append(files, File{ID: name, Source: "packet", Path: name, SHA256: hex.EncodeToString(sum[:])})
	}
	write(t, dir, manifestFor("orchestrator", files, []Source{{ID: "packet", Root: "."}}))
	p, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"environment.sh", "init.sh", "de-init.sh"} {
		if digest, ok := p.Digest(name); !ok || len(digest) != 64 {
			t.Errorf("Digest(%q) = %q, %v", name, digest, ok)
		}
	}
}

func TestAScriptDigestMismatchIsRefused(t *testing.T) {
	dir := packetDir(t)
	if err := os.WriteFile(filepath.Join(dir, "init.sh"), []byte("exit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, dir, manifestFor("orchestrator", []File{
		roleFile(roleText),
		{ID: "init", Source: "packet", Path: "init.sh", SHA256: strings.Repeat("0", 64)},
	}, []Source{{ID: "packet", Root: "."}}))
	_, err := Load(dir)
	assertRefused(t, err, "init.sh", "declared sha256 does not match")
}

func TestAScriptResolvingOutsideThePacketIsRefused(t *testing.T) {
	dir := packetDir(t)
	outside := filepath.Join(filepath.Dir(dir), "outside-init.sh")
	body := "exit 0\n"
	if err := os.WriteFile(outside, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "init.sh")); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	write(t, dir, manifestFor("orchestrator", []File{
		roleFile(roleText),
		{ID: "init", Source: "packet", Path: "init.sh", SHA256: hex.EncodeToString(sum[:])},
	}, []Source{{ID: "packet", Root: "."}}))
	_, err := Load(dir)
	assertRefused(t, err, "init.sh", "resolves outside the packet")
}
