// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package registrylink maintains the fleet's registry link indexes.
//
// The run writer owns them: `_live` while a step runs; exactly one of
// `_attention`, `_waiting`, `_succeeded` or `_closed` once the route leaves the
// live set. The links are enumeration only — the leaf's rows remain the
// authority — so a stale link cannot fake a status.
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
	// AttentionDirectory holds suspended routes that need a decision.
	AttentionDirectory = "_attention"
	// WaitingDirectory holds suspended routes waiting on a lease or dependency.
	WaitingDirectory = "_waiting"
	// SucceededDirectory holds terminal routes whose outcome is delivered.
	SucceededDirectory = "_succeeded"
	// ClosedDirectory holds terminal routes with an authorised non-delivery
	// outcome.
	ClosedDirectory = "_closed"
)

// Bucket is one finished or suspended index.
type Bucket string

const (
	BucketAttention Bucket = AttentionDirectory
	BucketWaiting   Bucket = WaitingDirectory
	BucketSucceeded Bucket = SucceededDirectory
	BucketClosed    Bucket = ClosedDirectory
)

func (b Bucket) valid() bool {
	switch b {
	case BucketAttention, BucketWaiting, BucketSucceeded, BucketClosed:
		return true
	}
	return false
}

// Live publishes the leaf as live for the step that is starting.
func Live(root, leaf string) error {
	return place(root, leaf, LiveDirectory)
}

// Suspend moves the leaf to the attention or waiting index.
func Suspend(root, leaf string, bucket Bucket) error {
	if bucket != BucketAttention && bucket != BucketWaiting {
		return errors.New("suspend bucket must be attention or waiting")
	}
	return place(root, leaf, string(bucket))
}

// Finish moves the leaf to the terminal index its outcome names.
func Finish(root, leaf string, bucket Bucket) error {
	if bucket != BucketSucceeded && bucket != BucketClosed {
		return errors.New("finish bucket must be succeeded or closed")
	}
	return place(root, leaf, string(bucket))
}

// Clear removes every link for the leaf.
func Clear(root, leaf string) error {
	for _, directory := range []string{LiveDirectory, AttentionDirectory, WaitingDirectory, SucceededDirectory, ClosedDirectory} {
		if err := remove(root, leaf, directory); err != nil {
			return err
		}
	}
	return nil
}

// place clears every other index and writes the chosen one, so the leaf is in
// exactly one place.
func place(root, leaf, directory string) error {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(leaf) == "" {
		return nil
	}
	for _, other := range []string{LiveDirectory, AttentionDirectory, WaitingDirectory, SucceededDirectory, ClosedDirectory} {
		if other == directory {
			continue
		}
		if err := remove(root, leaf, other); err != nil {
			return err
		}
	}
	return write(root, leaf, directory)
}

// write records the leaf in one index. The target is relative so a mount
// survives being remounted elsewhere, and the link is named for the leaf so the
// key is the address.
func write(root, leaf, directory string) error {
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

// remove deletes the leaf's link from one index. A missing link is not an error.
func remove(root, leaf, directory string) error {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(leaf) == "" {
		return nil
	}
	err := os.Remove(filepath.Join(root, directory, filepath.Base(leaf)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
