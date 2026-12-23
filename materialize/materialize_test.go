// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package materialize

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tree builds a miniature repository: one role whose skill lives in the shared pool.
func tree(t *testing.T, roleLink, guideLink string) string {
	t.Helper()
	repo := t.TempDir()
	write := func(rel, body string) {
		path := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("agents/rca/role.md", "# Rca\n\n**Mission:** Find the cause.\n\nSee ["+roleLink+"]("+roleLink+").\n")
	write("agents/rca/preconditions.md", "# Preconditions\n\n- P1 Evidence exists.\n")
	write("docs/pool/skills/rca-determine/SKILL.md", "# Rca determine\n\nRead ["+guideLink+"]("+guideLink+").\n")
	write("docs/pool/skills/rca-determine/references/guide.md", "# Guide\n\nNo links here.\n")
	return repo
}

func writeFile(t *testing.T, repo, rel, body string) {
	t.Helper()
	path := filepath.Join(repo, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBuildMaterializesTheRequiredClosure(t *testing.T) {
	repo := tree(t, "../../docs/pool/skills/rca-determine/SKILL.md", "references/guide.md")
	root := filepath.Join(t.TempDir(), "root")
	manifest, err := Build(Options{
		Role:   "rca",
		Packet: filepath.Join(repo, "agents", "rca"),
		Pool:   filepath.Join(repo, "docs", "pool"),
		Root:   root,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	want := []string{
		"agents/rca/preconditions.md",
		"agents/rca/role.md",
		"docs/pool/skills/rca-determine/SKILL.md",
		"docs/pool/skills/rca-determine/references/guide.md",
	}
	var got []string
	for _, file := range manifest.Files {
		got = append(got, file.Path)
		if _, err := os.Stat(filepath.Join(root, file.Path)); err != nil {
			t.Fatalf("materialized file missing: %s", file.Path)
		}
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("files = %v, want %v", got, want)
	}
	if _, err := os.Stat(filepath.Join(root, "manifest.json")); err != nil {
		t.Fatal("root has no manifest")
	}
}

func TestBuildRefusesALinkOutsideTheSources(t *testing.T) {
	repo := tree(t, "../../tools/elsewhere.md", "references/guide.md")
	root := filepath.Join(t.TempDir(), "root")
	_, err := Build(Options{
		Role:   "rca",
		Packet: filepath.Join(repo, "agents", "rca"),
		Pool:   filepath.Join(repo, "docs", "pool"),
		Root:   root,
	})
	if !errors.Is(err, ErrMaterialize) || !strings.Contains(err.Error(), "outside the packet and the pool") {
		t.Fatalf("Build(escaping link) = %v, want a refusal naming the escape", err)
	}
}

func TestBuildRefusesAMissingTarget(t *testing.T) {
	repo := tree(t, "../../docs/pool/skills/rca-determine/missing.md", "references/guide.md")
	_, err := Build(Options{
		Role:   "rca",
		Packet: filepath.Join(repo, "agents", "rca"),
		Pool:   filepath.Join(repo, "docs", "pool"),
		Root:   filepath.Join(t.TempDir(), "root"),
	})
	if !errors.Is(err, ErrMaterialize) {
		t.Fatalf("Build(missing target) = %v, want ErrMaterialize", err)
	}
}

func TestInformationalLinksAreNotMaterialized(t *testing.T) {
	repo := tree(t, "../../docs/pool/skills/rca-determine/SKILL.md", "references/guide.md")
	inventory := `{"version":1,"documents":{"role.md":{"requires":[],"references":{` +
		`"docs/pool/skills/rca-determine/SKILL.md":"Repository source; not a role instruction."}}}}`
	if err := os.WriteFile(filepath.Join(repo, "agents", "rca", "instruction-dependencies.json"), []byte(inventory), 0o644); err != nil {
		t.Fatal(err)
	}
	build := func(include bool) []string {
		root := filepath.Join(t.TempDir(), "root")
		manifest, err := Build(Options{
			Role: "rca", Packet: filepath.Join(repo, "agents", "rca"),
			Pool: filepath.Join(repo, "docs", "pool"), Root: root, IncludeReferences: include,
		})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		var paths []string
		for _, file := range manifest.Files {
			paths = append(paths, file.Path)
		}
		return paths
	}
	for _, path := range build(false) {
		if strings.Contains(path, "docs/pool") {
			t.Fatalf("build(false) materialized an informational link: %s", path)
		}
	}
	found := false
	for _, path := range build(true) {
		if path == "docs/pool/skills/rca-determine/SKILL.md" {
			found = true
		}
	}
	if !found {
		t.Fatal("build(true) did not materialize the reference it was asked to include")
	}
}

// A role may cite a rationale document that lives outside the pool. The inventory
// classifies that link as informational, so it is not an instruction: the citation
// is left alone rather than refused for pointing outside the pool. Asking to
// materialize it anyway is still a refusal, because the pool is the only place a
// document may be copied from.
func TestAnInformationalLinkMayPointOutsideThePool(t *testing.T) {
	repo := tree(t, "../../docs/pool/skills/rca-determine/SKILL.md", "references/guide.md")
	const rationale = "docs/rationale.md"
	writeFile(t, repo, "agents/rca/role.md", "# Rca\n\n**Mission:** Find the cause.\n\nSee "+
		"[skill](../../docs/pool/skills/rca-determine/SKILL.md) and [why](../../"+rationale+").\n")
	writeFile(t, repo, rationale, "# Rationale\n")
	writeFile(t, repo, "agents/rca/instruction-dependencies.json", `{"version":1,"documents":{"role.md":`+
		`{"requires":[],"references":{"`+rationale+`":"Repository rationale; not a role instruction."}}}}`)

	root := filepath.Join(t.TempDir(), "root")
	manifest, err := Build(Options{
		Role:   "rca",
		Packet: filepath.Join(repo, "agents", "rca"),
		Pool:   filepath.Join(repo, "docs", "pool"),
		Root:   root,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	for _, file := range manifest.Files {
		if file.Path == rationale {
			t.Fatalf("an informational link was materialized: %s", file.Path)
		}
	}
	_, err = Build(Options{
		Role: "rca", Packet: filepath.Join(repo, "agents", "rca"),
		Pool: filepath.Join(repo, "docs", "pool"), Root: filepath.Join(t.TempDir(), "root"),
		IncludeReferences: true,
	})
	if !errors.Is(err, ErrMaterialize) || !strings.Contains(err.Error(), "outside the packet and the pool") {
		t.Fatalf("Build(include outside reference) = %v, want a refusal naming the pool", err)
	}
}

// Instructions are Markdown documents. A role may cite a script that lives at the
// repository root: the citation is not copied, it may point outside the pool, and
// it does not have to appear in the dependency inventory.
func TestANonMarkdownLinkIsACitation(t *testing.T) {
	repo := tree(t, "../../docs/pool/skills/rca-determine/SKILL.md", "references/guide.md")
	writeFile(t, repo, "agents/rca/role.md", "# Rca\n\n**Mission:** Find the cause.\n\nSee "+
		"[skill](../../docs/pool/skills/rca-determine/SKILL.md) and "+
		"[library](../../function-library.sh).\n")
	writeFile(t, repo, "function-library.sh", "#!/usr/bin/env bash\n")
	manifest, err := Build(Options{
		Role:   "rca",
		Packet: filepath.Join(repo, "agents", "rca"),
		Pool:   filepath.Join(repo, "docs", "pool"),
		Root:   filepath.Join(t.TempDir(), "root"),
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	for _, file := range manifest.Files {
		if file.Path == "function-library.sh" {
			t.Fatal("a citation was materialized as an instruction")
		}
	}
}

func TestBuildCopiesTheOptionalScriptsWithTheirMode(t *testing.T) {
	repo := tree(t, "../../docs/pool/skills/rca-determine/SKILL.md", "references/guide.md")
	for _, name := range []string{"environment.sh", "init.sh", "de-init.sh"} {
		path := filepath.Join(repo, "agents", "rca", name)
		if err := os.WriteFile(path, []byte("export LIFECYCLE_TEST=yes\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join(t.TempDir(), "root")
	manifest, err := Build(Options{Role: "rca", Packet: filepath.Join(repo, "agents", "rca"), Pool: filepath.Join(repo, "docs", "pool"), Root: root})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"environment.sh", "init.sh", "de-init.sh"} {
		rel := "agents/rca/" + name
		info, err := os.Stat(filepath.Join(root, rel))
		if err != nil || info.Mode().Perm() != 0o755 {
			t.Fatalf("%s mode = %v, %v", name, info, err)
		}
		found := false
		for _, file := range manifest.Files {
			if file.Path == rel && file.SHA256 != "" {
				found = true
			}
		}
		if !found {
			t.Errorf("%s is absent from the manifest", rel)
		}
	}
}
