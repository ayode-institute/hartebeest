// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package preflight

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ayode-institute/hartebeest/internal/lifecycle"
)

const maxProvenanceBytes = 1 << 20

const configProvenanceRemedy = "commit the config and keep it clean, run hc compile to write provenance.json, or write <config>.provenance.json"

type configProvenance struct {
	Version int                    `json:"version"`
	Kind    string                 `json:"kind"`
	Sources []configProvenanceFile `json:"sources"`
	Outputs []configProvenanceFile `json:"outputs"`
}

type configProvenanceFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// resolveConfig verifies the existing config bytes; it never materializes or
// rewrites them. A tracked config must be clean at HEAD. An untracked config is
// accepted only when a provenance manifest authenticates it and all its sources.
func resolveConfig(ctx context.Context, root, configPath, head string, options Options) (ConfigRecord, error) {
	path, relative, info, err := containedRegularFile(root, configPath)
	if err != nil {
		return ConfigRecord{}, refuse("P3", "route config must be a regular, non-symlink file inside the worktree: %v", err)
	}
	digest, err := lifecycle.FileDigest(path)
	if err != nil {
		return ConfigRecord{}, refuse("P3", "read route config: %v", err)
	}
	record := ConfigRecord{Path: path, SHA256: digest, Bytes: info.Size()}
	if err := requireGitWorktree(ctx, root, options); err != nil {
		return ConfigRecord{}, err
	}
	tracked, clean, err := gitPathState(ctx, root, relative, options)
	if err != nil {
		return ConfigRecord{}, refuse("P3", "determine route config Git state: %v", err)
	}
	record.Tracked, record.Clean = tracked, clean
	if tracked {
		if !clean {
			return record, refuse("P3", "tracked route config differs from HEAD; %s", configProvenanceRemedy)
		}
		record.Source = fmt.Sprintf("git:%s:%s", head, filepath.ToSlash(relative))
		return record, nil
	}

	manifestPath, err := findConfigProvenance(path)
	if err != nil {
		return record, err
	}
	if manifestPath == "" {
		return record, refuse("P3", "untracked route config has no verified provenance; %s", configProvenanceRemedy)
	}
	manifest, err := readConfigProvenance(root, manifestPath)
	if err != nil {
		return record, err
	}
	if err := verifyConfigProvenanceOutput(root, path, manifestPath, digest, manifest); err != nil {
		return record, err
	}
	record.Source = "provenance:" + manifestPath
	record.ManifestPath = manifestPath
	record.ManifestSHA256, err = lifecycle.FileDigest(manifestPath)
	if err != nil {
		return record, refuse("P3", "read config provenance manifest: %v", err)
	}
	for _, source := range manifest.Sources {
		sourceRecord, sourceErr := verifyConfigProvenanceSource(ctx, root, source, options)
		if sourceErr != nil {
			return record, sourceErr
		}
		record.Sources = append(record.Sources, sourceRecord)
	}
	sort.Slice(record.Sources, func(i, j int) bool { return record.Sources[i].Path < record.Sources[j].Path })
	record.SourcesSHA256 = digestJSON(record.Sources)
	return record, nil
}

// currentConfigDigest repeats only the file identity check needed by Verify.
// Provenance and Git state were established by the frozen preparation record.
func currentConfigDigest(root, configPath string) (string, error) {
	path, _, _, err := containedRegularFile(root, configPath)
	if err != nil {
		return "", err
	}
	return lifecycle.FileDigest(path)
}

func containedRegularFile(root, name string) (path, relative string, info os.FileInfo, err error) {
	if strings.TrimSpace(name) == "" {
		return "", "", nil, errors.New("path is empty")
	}
	path = name
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	path = filepath.Clean(path)
	if !pathWithin(root, path) {
		return "", "", nil, errors.New("path escapes the worktree")
	}
	relative, err = filepath.Rel(root, path)
	if err != nil {
		return "", "", nil, err
	}
	info, err = os.Lstat(path)
	if err != nil {
		return "", "", nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", "", nil, errors.New("path is not a regular, non-symlink file")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", "", nil, err
	}
	if !pathWithin(root, resolved) {
		return "", "", nil, errors.New("path resolves outside the worktree")
	}
	return path, relative, info, nil
}

func requireGitWorktree(ctx context.Context, root string, options Options) error {
	result := runCaptured(ctx, []string{"git", "rev-parse", "--is-inside-work-tree"}, root, os.Environ(), options.Timeouts.Environment, options.Timeouts.Grace)
	if result.Err != nil || result.Record.Status != 0 || strings.TrimSpace(string(result.Stdout)) != "true" {
		return refuse("P3", "route config must be inside a Git worktree")
	}
	return nil
}

func gitPathState(ctx context.Context, root, relative string, options Options) (tracked, clean bool, err error) {
	relative = filepath.ToSlash(relative)
	listed := runCaptured(ctx, []string{"git", "ls-files", "--error-unmatch", "--", relative}, root, os.Environ(), options.Timeouts.Environment, options.Timeouts.Grace)
	if listed.Record.TimedOut || listed.Record.Canceled || (listed.Err != nil && listed.Record.Status != 1) {
		return false, false, errors.New("git ls-files failed")
	}
	tracked = listed.Record.Status == 0
	status := runCaptured(ctx, []string{"git", "status", "--porcelain", "--", relative}, root, os.Environ(), options.Timeouts.Environment, options.Timeouts.Grace)
	if status.Err != nil || status.Record.Status != 0 {
		return false, false, errors.New("git status failed")
	}
	clean = tracked && len(status.Stdout) == 0
	return tracked, clean, nil
}

func findConfigProvenance(configPath string) (string, error) {
	candidates := []string{filepath.Join(filepath.Dir(configPath), "provenance.json"), configPath + ".provenance.json"}
	for _, candidate := range candidates {
		info, err := os.Lstat(candidate)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", refuse("P3", "inspect config provenance manifest: %v", err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "", refuse("P3", "config provenance manifest must be a regular, non-symlink file: %s", candidate)
		}
		return candidate, nil
	}
	return "", nil
}

func readConfigProvenance(root, path string) (configProvenance, error) {
	var manifest configProvenance
	_, _, _, err := containedRegularFile(root, path)
	if err != nil {
		return manifest, refuse("P3", "config provenance manifest escapes the worktree or is not regular: %v", err)
	}
	file, err := os.Open(path)
	if err != nil {
		return manifest, refuse("P3", "open config provenance manifest: %v", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, maxProvenanceBytes+1))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		return manifest, refuse("P3", "decode config provenance manifest: %v", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return manifest, refuse("P3", "config provenance manifest contains trailing data")
	}
	if manifest.Version != 1 || manifest.Kind != "hc.compile" {
		return manifest, refuse("P3", "config provenance manifest must have version 1 and kind hc.compile")
	}
	if len(manifest.Sources) == 0 {
		return manifest, refuse("P3", "config provenance manifest has no sources")
	}
	return manifest, nil
}

func verifyConfigProvenanceOutput(root, configPath, manifestPath, configDigest string, manifest configProvenance) error {
	matches := []configProvenanceFile{}
	seen := map[string]struct{}{}
	for _, output := range manifest.Outputs {
		if !validDigest(output.SHA256) {
			return refuse("P3", "config provenance output %q has an invalid SHA-256", output.Path)
		}
		if output.Path == "" || filepath.IsAbs(output.Path) || filepath.Clean(filepath.FromSlash(output.Path)) == "." {
			return refuse("P3", "config provenance output path must be relative and non-empty: %q", output.Path)
		}
		normalized := filepath.Clean(filepath.FromSlash(output.Path))
		if _, duplicate := seen[normalized]; duplicate {
			return refuse("P3", "config provenance output path is listed more than once: %q", output.Path)
		}
		seen[normalized] = struct{}{}

		candidates := []string{filepath.Clean(filepath.Join(filepath.Dir(manifestPath), normalized))}
		rootCandidate := filepath.Clean(filepath.Join(root, normalized))
		if rootCandidate != candidates[0] {
			candidates = append(candidates, rootCandidate)
		}
		matched := false
		var selected string
		for _, candidate := range candidates {
			if !pathWithin(root, candidate) {
				return refuse("P3", "config provenance output path escapes the worktree: %q", output.Path)
			}
			if candidate == filepath.Clean(configPath) {
				matched = true
			}
			if _, err := os.Lstat(candidate); err == nil {
				// The manifest-directory file is authoritative when it exists. A
				// mismatch must never fall back to a different root-level file.
				selected = candidate
				break
			} else if !os.IsNotExist(err) {
				return refuse("P3", "inspect config provenance output %q: %v", output.Path, err)
			}
		}
		if matched {
			matches = append(matches, output)
		}
		if selected == "" {
			return refuse("P3", "config provenance output %q is missing; expected SHA-256 %s, actual file missing", output.Path, output.SHA256)
		}
		path, _, _, err := containedRegularFile(root, selected)
		if err != nil {
			return refuse("P3", "config provenance output %q is not a contained regular file: %v", output.Path, err)
		}
		digest, err := lifecycle.FileDigest(path)
		if err != nil {
			return refuse("P3", "read config provenance output %q: %v", output.Path, err)
		}
		if !strings.EqualFold(digest, output.SHA256) {
			if path == filepath.Clean(configPath) {
				return refuse("P3", "route config digest differs from its provenance output %q: expected SHA-256 %s, actual %s; regenerate it with hc compile or update <config>.provenance.json", output.Path, output.SHA256, digest)
			}
			return refuse("P3", "config provenance output %q digest differs: expected SHA-256 %s, actual %s", output.Path, output.SHA256, digest)
		}
	}
	if len(matches) != 1 {
		return refuse("P3", "config provenance manifest must name the route config exactly once in outputs; %s", configProvenanceRemedy)
	}
	if !strings.EqualFold(matches[0].SHA256, configDigest) {
		return refuse("P3", "route config digest differs from its provenance output %q: expected SHA-256 %s, actual %s; regenerate it with hc compile or update <config>.provenance.json", matches[0].Path, matches[0].SHA256, configDigest)
	}
	return nil
}

func verifyConfigProvenanceSource(ctx context.Context, root string, source configProvenanceFile, options Options) (SourceRecord, error) {
	record := SourceRecord{}
	if source.Path == "" || filepath.IsAbs(source.Path) || filepath.Clean(filepath.FromSlash(source.Path)) == "." {
		return record, refuse("P3", "config provenance source path must be worktree-relative and non-empty: %q", source.Path)
	}
	if !validDigest(source.SHA256) {
		return record, refuse("P3", "config provenance source %q has an invalid SHA-256", source.Path)
	}
	path, relative, _, err := containedRegularFile(root, filepath.FromSlash(source.Path))
	if err != nil {
		return record, refuse("P3", "config provenance source %q is not a contained regular file: %v", source.Path, err)
	}
	digest, err := lifecycle.FileDigest(path)
	if err != nil {
		return record, refuse("P3", "read config provenance source %q: %v", source.Path, err)
	}
	if !strings.EqualFold(digest, source.SHA256) {
		return record, refuse("P3", "config provenance source %q current digest differs from the manifest; rerun hc compile or update the manifest", source.Path)
	}
	tracked, clean, err := gitPathState(ctx, root, relative, options)
	if err != nil {
		return record, refuse("P3", "determine Git state for provenance source %q: %v", source.Path, err)
	}
	return SourceRecord{Path: filepath.ToSlash(relative), SHA256: digest, Tracked: tracked, Clean: clean}, nil
}

func validDigest(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 32
}
