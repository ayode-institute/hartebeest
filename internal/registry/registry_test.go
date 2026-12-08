// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package registry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The address is the one thing every writer depends on, so its shape is pinned
// literally rather than derived: a change here silently re-addresses every leaf.
func TestAddressIsTheDeclaredGeometry(t *testing.T) {
	cases := map[string]struct {
		project string
		number  int
		want    string
	}{
		"one":                 {"blesbok", 1, "blesbok/00/00/00/01/blesbok-00000001"},
		"issue 4979":          {"codermerlin.academy-backend", 4979, "codermerlin-academy-backend/00/00/49/79/codermerlin-academy-backend-00004979"},
		"six digits":          {"klipspringer", 123456, "klipspringer/00/12/34/56/klipspringer-00123456"},
		"eight digits":        {"hartebeest", 99999999, "hartebeest/99/99/99/99/hartebeest-99999999"},
		"shard boundary":      {"sassaby", 100, "sassaby/00/00/01/00/sassaby-00000100"},
		"single 9":            {"sassaby", 9, "sassaby/00/00/00/09/sassaby-00000009"},
		"upper cased":         {"Sassaby", 42, "sassaby/00/00/00/42/sassaby-00000042"},
		"dots become hyphens": {"api.example", 7, "api-example/00/00/00/07/api-example-00000007"},
	}
	for name, test := range cases {
		got, err := Address(test.project, test.number)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if filepath.ToSlash(got) != test.want {
			t.Fatalf("%s: address = %q, want %q", name, got, test.want)
		}
	}
}

// Refusals are the other half of a pure function: a number the geometry cannot
// name is a schema event, and a name that can escape its root is not an address.
func TestAddressRefusesWhatItCannotName(t *testing.T) {
	cases := map[string]struct {
		project string
		number  int
		want    string
	}{
		"zero":               {"blesbok", 0, "outside 1.."},
		"negative":           {"blesbok", -1, "outside 1.."},
		"above the geometry": {"blesbok", 100_000_000, "outside 1.."},
		"parent reference":   {"../etc", 1, "not an address character"},
		"separator":          {"a/b", 1, "not an address character"},
		"empty":              {"", 1, "is empty"},
		"leading hyphen":     {"-root", 1, "begins or ends with a hyphen"},
		"space":              {"two words", 1, "not an address character"},
	}
	for name, test := range cases {
		_, err := Address(test.project, test.number)
		if err == nil {
			t.Fatalf("%s: accepted", name)
		}
		if !strings.Contains(err.Error(), test.want) {
			t.Fatalf("%s: refusal %q does not name %q", name, err, test.want)
		}
	}
}

// Two launchers for one issue must both succeed, and neither may widen the leaf.
func TestEnsureIsIdempotentAndOwnerOnly(t *testing.T) {
	root := t.TempDir()
	leaf, err := Leaf(root, "blesbok", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := Ensure(leaf); err != nil {
		t.Fatalf("first: %v", err)
	}
	if err := Ensure(leaf); err != nil {
		t.Fatalf("second launcher refused the same leaf: %v", err)
	}
	info, err := os.Stat(leaf)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != leafMode {
		t.Fatalf("leaf mode = %04o, want %04o", mode, leafMode)
	}
}

// A pre-existing leaf with wider access is refused rather than repaired: a silent
// chmod on a shared host changes records somebody else may already be writing.
func TestEnsureRefusesAWiderLeaf(t *testing.T) {
	root := t.TempDir()
	leaf, err := Leaf(root, "blesbok", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(leaf, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(leaf, 0o755); err != nil {
		t.Fatal(err)
	}
	err = Ensure(leaf)
	if err == nil {
		t.Fatal("a world-readable leaf was accepted")
	}
	if !strings.Contains(err.Error(), "exists with mode 0755") {
		t.Fatalf("refusal does not name the mode it found: %v", err)
	}
}

// The run's own record of which issue it serves comes from the selection the plan
// made, and exactly one issue is the rule.
func TestReadSelectionTakesExactlyOneIssue(t *testing.T) {
	directory := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	selected, err := ReadSelection(write("one.json",
		`{"v":1,"repository":"ayode-institute/blesbok","issues":[{"number":1,"selected":true},{"number":2,"selected":false}]}`))
	if err != nil {
		t.Fatalf("one selected issue refused: %v", err)
	}
	if selected.Project != "blesbok" || selected.Number != 1 || selected.Ref() != "ayode-institute/blesbok#1" {
		t.Fatalf("selection = %+v, want ayode-institute/blesbok#1", selected)
	}
	dotted, err := ReadSelection(write("dotted.json",
		`{"v":1,"repository":"ayode-institute/codermerlin.academy-backend","issues":[{"number":4979,"selected":true}]}`))
	if err != nil {
		t.Fatalf("a dotted repository was refused: %v", err)
	}
	if dotted.Project != "codermerlin-academy-backend" || dotted.Ref() != "ayode-institute/codermerlin.academy-backend#4979" {
		t.Fatalf("dotted selection = %+v", dotted)
	}

	declined, err := ReadSelection(write("declined.json",
		`{"v":1,"repository":"ayode-institute/blesbok","issues":[{"number":1,"selected":false}]}`))
	if err != nil {
		t.Fatalf("a declined single issue lost its address: %v", err)
	}
	if declined.Number != 1 || declined.Ref() != "ayode-institute/blesbok#1" {
		t.Fatalf("declined selection = %+v, want ayode-institute/blesbok#1", declined)
	}

	// The dispatcher also reports a single-issue decision flat: the number beside
	// the verdict the state machine's edge reads.
	flat, err := ReadSelection(write("flat.json",
		`{"selected":true,"issue":4979,"repository":"ayode-institute/codermerlin.academy-backend","verdict":"selected"}`))
	if err != nil {
		t.Fatalf("the flat single-issue form was refused: %v", err)
	}
	if flat.Project != "codermerlin-academy-backend" || flat.Ref() != "ayode-institute/codermerlin.academy-backend#4979" {
		t.Fatalf("flat selection = %+v", flat)
	}
	if _, err := ReadSelection(write("empty.json",
		`{"repository":"ayode-institute/blesbok"}`)); err == nil || !strings.Contains(err.Error(), "names no issue") {
		t.Fatalf("a selection that names nothing was not refused by name: %v", err)
	}
	if _, err := ReadSelection(write("several-none.json",
		`{"repository":"ayode-institute/blesbok","issues":[{"number":1},{"number":2}]}`)); err == nil ||
		!strings.Contains(err.Error(), "#1, #2") {
		t.Fatalf("an unselected set of several was not refused by name: %v", err)
	}

	_, err = ReadSelection(write("two.json",
		`{"v":1,"repository":"ayode-institute/blesbok","issues":[{"number":1,"selected":true},{"number":2,"selected":true}]}`))
	if err == nil {
		t.Fatal("two selected issues were accepted; one instance serves one issue")
	}
	if !strings.Contains(err.Error(), "#1, #2") || !strings.Contains(err.Error(), "umbrella") {
		t.Fatalf("the refusal does not name both issues and the remedy: %v", err)
	}
}

// The canonical issue form is one grammar shared by the launcher and every
// writer: owner/repository#number. A bare project, a missing owner, or a
// non-positive number is not an issue address.
func TestParseRefReadsTheCanonicalIssue(t *testing.T) {
	repository, number, err := ParseRef("ayode-institute/blesbok#2")
	if err != nil || repository != "ayode-institute/blesbok" || number != 2 {
		t.Fatalf("ParseRef = %q %d %v", repository, number, err)
	}
	for _, ref := range []string{"blesbok#2", "ayode-institute/blesbok", "ayode-institute/blesbok#0",
		"ayode-institute/blesbok#x", "ayode-institute/blesbok#2#3", " ayode-institute/blesbok#2"} {
		if _, _, err := ParseRef(ref); err == nil {
			t.Fatalf("ref %q was accepted", ref)
		}
	}
	if err := CheckRef("ayode-institute/blesbok#2", "blesbok", 2); err != nil {
		t.Fatalf("a matching ref was refused: %v", err)
	}
	// The leaf project is the repository name with dots replaced by hyphens; the
	// canonical issue keeps the dots. Both written forms normalize to one address.
	for _, project := range []string{"codermerlin-academy-backend", "codermerlin.academy-backend"} {
		if err := CheckRef("ayode-institute/codermerlin.academy-backend#2", project, 2); err != nil {
			t.Fatalf("a dotted repository was refused against project %q: %v", project, err)
		}
	}
	for name, check := range map[string]func() error{
		"another project": func() error { return CheckRef("ayode-institute/blesbok#2", "klipspringer", 2) },
		"another number":  func() error { return CheckRef("ayode-institute/blesbok#2", "blesbok", 3) },
	} {
		if err := check(); err == nil {
			t.Fatalf("a ref naming %s was accepted", name)
		}
	}
}
