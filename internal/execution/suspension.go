// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// suspensionDirectory is the registry index of parked routes. It sits beside
// `_live`, holds one relative symlink per leaf whose newest route-state row is a
// stop, and is written by the run writer at the stop. It is enumeration only:
// the leaf's `@state` row stays the authority, so a stale link cannot fake a
// suspension.
const suspensionDirectory = "_suspended"

// markSuspended records that a route stopped and has not resumed. The stopped
// `@state` row is the fact; the link lets a reader find it without walking the
// registry tree.
//
// The registry root is the one the leaf is addressed under. A run with no
// registry has no index and no leaf, so there is nothing to mark.
func markSuspended(planning planningRecord, leaf string) {
	if strings.TrimSpace(planning.RegistryRoot) == "" || strings.TrimSpace(leaf) == "" {
		return
	}
	directory := filepath.Join(planning.RegistryRoot, suspensionDirectory)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		warnState("suspended index: %v", err)
		return
	}
	// The store keeps link targets relative so a mount survives being remounted
	// elsewhere; the target is the leaf the run already addressed.
	target, err := filepath.Rel(directory, leaf)
	if err != nil {
		warnState("suspended index: %v", err)
		return
	}
	link := filepath.Join(directory, filepath.Base(leaf))
	// The key is the leaf, so an existing entry for it can only name the same
	// address; replacing it is idempotent.
	if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
		warnState("suspended index: %v", err)
		return
	}
	if err := os.Symlink(target, link); err != nil {
		warnState("suspended index: %v", err)
	}
}

// clearSuspended removes a leaf's parked mark. A resume clears it as soon as the
// operator's action is accepted, and a terminal completion clears it because the
// route no longer awaits anyone.
func clearSuspended(planning planningRecord, leaf string) {
	if strings.TrimSpace(planning.RegistryRoot) == "" || strings.TrimSpace(leaf) == "" {
		return
	}
	link := filepath.Join(planning.RegistryRoot, suspensionDirectory, filepath.Base(leaf))
	if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
		warnState("suspended index: %v", err)
	}
}
