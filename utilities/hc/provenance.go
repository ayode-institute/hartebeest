// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

const (
	provenanceVersion  = 1
	provenanceKind     = "hc.compile"
	provenanceFileName = "provenance.json"
)

type provenanceDocument struct {
	Version int              `json:"version"`
	Kind    string           `json:"kind"`
	Sources []provenanceFile `json:"sources"`
	Outputs []provenanceFile `json:"outputs"`
}

type provenanceFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// writeProvenance records the source and compiled bytes in the staged tree.
// The manifest itself is written last and is therefore not one of its outputs.
func writeProvenance(root, dir string) error {
	sources, err := provenanceFiles(filepath.Join(root, agentsDirectory), root)
	if err != nil {
		return fmt.Errorf("provenance sources: %w", err)
	}
	outputs, err := provenanceFiles(dir, dir)
	if err != nil {
		return fmt.Errorf("provenance outputs: %w", err)
	}
	document := provenanceDocument{
		Version: provenanceVersion,
		Kind:    provenanceKind,
		Sources: sources,
		Outputs: outputs,
	}
	body, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, provenanceFileName), append(body, '\n'), 0o644)
}

// provenanceFiles returns regular files below treeRoot, with paths relative to
// pathRoot and sorted lexically for deterministic encoding.
func provenanceFiles(treeRoot, pathRoot string) ([]provenanceFile, error) {
	files := []provenanceFile{}
	err := filepath.WalkDir(treeRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		// A symlink aliases bytes recorded under their real path (for example
		// .agents/skills/* -> .agents/roles/*). It carries no source bytes of
		// its own, and the provenance verifier only accepts regular files.
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s: not a regular file", path)
		}
		rel, err := filepath.Rel(pathRoot, path)
		if err != nil {
			return err
		}
		digest, err := fileSHA256(path)
		if err != nil {
			return err
		}
		files = append(files, provenanceFile{Path: filepath.ToSlash(rel), SHA256: digest})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

func fileSHA256(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
