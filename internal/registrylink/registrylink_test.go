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

func TestIndexesMoveTheLeafBetweenExactlyOneBucket(t *testing.T) {
	root := t.TempDir()
	leaf := filepath.Join(root, "proj", "00", "00", "00", "01", "proj-00000001")
	if err := os.MkdirAll(leaf, 0o700); err != nil {
		t.Fatal(err)
	}
	key := filepath.Base(leaf)
	links := map[string]string{
		"live":      filepath.Join(root, LiveDirectory, key),
		"attention": filepath.Join(root, AttentionDirectory, key),
		"waiting":   filepath.Join(root, WaitingDirectory, key),
		"succeeded": filepath.Join(root, SucceededDirectory, key),
		"closed":    filepath.Join(root, ClosedDirectory, key),
	}
	only := func(want string) {
		t.Helper()
		for name, link := range links {
			_, err := os.Lstat(link)
			if name == want {
				if err != nil {
					t.Fatalf("%s link missing: %v", name, err)
				}
				if got := linkTarget(t, link); got != leaf {
					t.Fatalf("%s target = %q, want %q", name, got, leaf)
				}
				continue
			}
			if !os.IsNotExist(err) {
				t.Fatalf("%s link survived while %s was expected: %v", name, want, err)
			}
		}
	}

	if err := Live(root, leaf); err != nil {
		t.Fatal(err)
	}
	only("live")

	if err := Suspend(root, leaf, BucketAttention); err != nil {
		t.Fatal(err)
	}
	only("attention")

	if err := Suspend(root, leaf, BucketWaiting); err != nil {
		t.Fatal(err)
	}
	only("waiting")

	if err := Finish(root, leaf, BucketSucceeded); err != nil {
		t.Fatal(err)
	}
	only("succeeded")

	if err := Finish(root, leaf, BucketClosed); err != nil {
		t.Fatal(err)
	}
	only("closed")

	if err := Clear(root, leaf); err != nil {
		t.Fatal(err)
	}
	for name, link := range links {
		if _, err := os.Lstat(link); !os.IsNotExist(err) {
			t.Fatalf("clear left %s: %v", name, err)
		}
	}
}

func TestSuspensionAndFinishRefuseTheWrongBucket(t *testing.T) {
	root := t.TempDir()
	leaf := filepath.Join(root, "proj", "proj-00000001")
	if err := os.MkdirAll(leaf, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Suspend(root, leaf, BucketSucceeded); err == nil {
		t.Fatal("a suspension was accepted into the succeeded index")
	}
	if err := Finish(root, leaf, BucketAttention); err == nil {
		t.Fatal("a terminal was accepted into the attention index")
	}
}
