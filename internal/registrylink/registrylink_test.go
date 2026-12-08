// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package registrylink

import (
	"os"
	"path/filepath"
	"testing"
)

func linkTarget(t *testing.T, link string) string {
	t.Helper()
	target, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("read link %s: %v", link, err)
	}
	if filepath.IsAbs(target) {
		t.Fatalf("link target is absolute: %q", target)
	}
	return filepath.Clean(filepath.Join(filepath.Dir(link), target))
}

func TestIndexesMoveTheLeafBetweenBuckets(t *testing.T) {
	root := t.TempDir()
	leaf := filepath.Join(root, "proj", "00", "00", "00", "01", "proj-00000001")
	if err := os.MkdirAll(leaf, 0o700); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(root, LiveDirectory, "proj-00000001")
	suspended := filepath.Join(root, SuspendedDirectory, "proj-00000001")
	succeeded := filepath.Join(root, SucceededDirectory, "proj-00000001")

	if err := Live(root, leaf); err != nil {
		t.Fatal(err)
	}
	if got := linkTarget(t, live); got != leaf {
		t.Fatalf("live target = %q, want %q", got, leaf)
	}

	if err := Suspended(root, leaf); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(live); !os.IsNotExist(err) {
		t.Fatalf("a stopped route kept its live link: %v", err)
	}
	if got := linkTarget(t, suspended); got != leaf {
		t.Fatalf("suspended target = %q, want %q", got, leaf)
	}

	if err := Succeeded(root, leaf); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(suspended); !os.IsNotExist(err) {
		t.Fatalf("a completed route stayed suspended: %v", err)
	}
	if got := linkTarget(t, succeeded); got != leaf {
		t.Fatalf("succeeded target = %q, want %q", got, leaf)
	}

	if err := ClearFinished(root, leaf); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{suspended, succeeded} {
		if _, err := os.Lstat(link); !os.IsNotExist(err) {
			t.Fatalf("clear left %s: %v", link, err)
		}
	}
}

func TestAbandonedTerminalStaysInTheAttentionIndex(t *testing.T) {
	root := t.TempDir()
	leaf := filepath.Join(root, "proj", "proj-00000001")
	if err := os.MkdirAll(leaf, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Terminal(root, leaf, AbandonedTerminal); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, SuspendedDirectory, "proj-00000001")); err != nil {
		t.Fatalf("an abandoned route is not in the attention index: %v", err)
	}
	other := filepath.Join(root, "proj2", "proj2-00000002")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Terminal(root, other, "delivered"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, SucceededDirectory, "proj2-00000002")); err != nil {
		t.Fatalf("a delivered route is not in the completed index: %v", err)
	}
}
