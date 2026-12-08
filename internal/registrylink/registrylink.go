// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package registrylink maintains the fleet's registry link indexes.
//
// The run writer owns them: `_live` while a step runs, `_suspended` or
// `_succeeded` once the route leaves the live set. The links are enumeration
// only — the leaf's `@state` rows remain the authority — so a stale link cannot
// fake a status.
package registrylink

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	// LiveDirectory holds one relative link per leaf with a running step.
	LiveDirectory = "_live"
	// SuspendedDirectory holds one relative link per route that stopped or
	// reached the machine's negative terminal.
	SuspendedDirectory = "_suspended"
	// SucceededDirectory holds one relative link per route that completed.
	SucceededDirectory = "_succeeded"
	// AbandonedTerminal is the machine's negative terminal. A route that ends
	// there did not succeed, so it stays in the attention index.
	AbandonedTerminal = "abandoned"
)

// Live publishes the leaf as live for the step that is starting.
func Live(root, leaf string) error {
	return write(root, leaf, LiveDirectory)
}

// ClearLive removes the leaf's live mark.
func ClearLive(root, leaf string) error {
	return remove(root, leaf, LiveDirectory)
}

// Suspended moves the leaf to the attention index: a stop, or the negative
// terminal. The live and succeeded marks are cleared, so the leaf is in exactly
// one place.
func Suspended(root, leaf string) error {
	if err := ClearLive(root, leaf); err != nil {
		return err
	}
	if err := remove(root, leaf, SucceededDirectory); err != nil {
		return err
	}
	return write(root, leaf, SuspendedDirectory)
}

// Succeeded moves the leaf to the completed index. The live and suspended marks
// are cleared.
func Succeeded(root, leaf string) error {
	if err := ClearLive(root, leaf); err != nil {
		return err
	}
	if err := remove(root, leaf, SuspendedDirectory); err != nil {
		return err
	}
	return write(root, leaf, SucceededDirectory)
}

// Terminal moves the leaf to the finished index its terminal names: the negative
// terminal stays in the attention index, every other terminal is a completion.
func Terminal(root, leaf, state string) error {
	if state == AbandonedTerminal {
		return Suspended(root, leaf)
	}
	return Succeeded(root, leaf)
}

// ClearFinished removes both finished marks. A resume or a new run is the
// operator acting on the issue, which is the acknowledgement.
func ClearFinished(root, leaf string) error {
	if err := remove(root, leaf, SuspendedDirectory); err != nil {
		return err
	}
	return remove(root, leaf, SucceededDirectory)
}

// write records the leaf in one index. The target is relative so a mount
// survives being remounted elsewhere, and the link is named for the leaf so the
// key is the address.
func write(root, leaf, directory string) error {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(leaf) == "" {
		return nil
	}
	index := filepath.Join(root, directory)
	if err := os.MkdirAll(index, 0o700); err != nil {
		return err
	}
	target, err := filepath.Rel(index, leaf)
	if err != nil {
		return err
	}
	link := filepath.Join(index, filepath.Base(leaf))
	// The key is the leaf, so an existing entry for it can only name the same
	// address; replacing it is idempotent.
	if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Symlink(target, link)
}

// remove clears one index entry.
func remove(root, leaf, directory string) error {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(leaf) == "" {
		return nil
	}
	link := filepath.Join(root, directory, filepath.Base(leaf))
	if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
