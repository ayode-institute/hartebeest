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

// The finished indexes sit beside `_live` and hold one relative symlink per leaf
// that was once live and has left the live set. They are enumeration only: the
// leaf's newest `@state` row stays the authority, and a stale link cannot fake a
// status.
const (
	suspensionDirectory = "_suspended"
	succeededDirectory  = "_succeeded"
)

// abandonedTerminal is the machine's negative terminal. A route that ends there
// did not succeed, so it stays in the attention index even though it is
// terminal; every other terminal is a completion. The fleet's machines name
// their negative terminal `abandoned`; a machine without one never reaches this
// branch.
const abandonedTerminal = "abandoned"

// markSuspended moves a leaf to the attention index: a stop, or a terminal the
// machine names abandoned. The succeeded mark is cleared so the leaf is in
// exactly one place.
func markSuspended(planning planningRecord, leaf string) {
	writeIndexLink(planning, leaf, suspensionDirectory)
	removeIndexLink(planning, leaf, succeededDirectory)
}

// markSucceeded moves a leaf to the completed index when its route reached a
// terminal that is not the negative one. The suspension mark is cleared.
func markSucceeded(planning planningRecord, leaf string) {
	writeIndexLink(planning, leaf, succeededDirectory)
	removeIndexLink(planning, leaf, suspensionDirectory)
}

// clearFinished removes both finished marks. A resume or a new run is the
// operator acting on the issue, which is the acknowledgement.
func clearFinished(planning planningRecord, leaf string) {
	removeIndexLink(planning, leaf, suspensionDirectory)
	removeIndexLink(planning, leaf, succeededDirectory)
}

// markTerminal moves a leaf to the finished index its terminal names: the
// machine's negative terminal stays in the attention index, every other
// terminal is a completion.
func markTerminal(planning planningRecord, leaf, state string) {
	if state == abandonedTerminal {
		markSuspended(planning, leaf)
		return
	}
	markSucceeded(planning, leaf)
}

// writeIndexLink records the leaf in one index. The registry root is the one the
// leaf is addressed under; a run with no registry has no index.
func writeIndexLink(planning planningRecord, leaf, directory string) {
	if strings.TrimSpace(planning.RegistryRoot) == "" || strings.TrimSpace(leaf) == "" {
		return
	}
	indexDirectory := filepath.Join(planning.RegistryRoot, directory)
	if err := os.MkdirAll(indexDirectory, 0o700); err != nil {
		warnState("finished index: %v", err)
		return
	}
	// The store keeps link targets relative so a mount survives being remounted
	// elsewhere; the target is the leaf the run already addressed.
	target, err := filepath.Rel(indexDirectory, leaf)
	if err != nil {
		warnState("finished index: %v", err)
		return
	}
	link := filepath.Join(indexDirectory, filepath.Base(leaf))
	// The key is the leaf, so an existing entry for it can only name the same
	// address; replacing it is idempotent.
	if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
		warnState("finished index: %v", err)
		return
	}
	if err := os.Symlink(target, link); err != nil {
		warnState("finished index: %v", err)
	}
}

// removeIndexLink clears one index entry. It is called for the index the leaf no
// longer belongs to, and on acknowledgement.
func removeIndexLink(planning planningRecord, leaf, directory string) {
	if strings.TrimSpace(planning.RegistryRoot) == "" || strings.TrimSpace(leaf) == "" {
		return
	}
	link := filepath.Join(planning.RegistryRoot, directory, filepath.Base(leaf))
	if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
		warnState("finished index: %v", err)
	}
}
