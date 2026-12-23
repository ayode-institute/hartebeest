// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package materialize builds one self-contained instruction root for one agent.
//
// The repository keeps every document once, arranged for humans: a role tree under
// agents/<role>/ and the shared instruction pool. Nothing there is
// duplicated and nothing is symlinked to fake containment.
//
// Self-containment belongs to the artifact the agent consumes. Materialize copies
// the role's documents and the shared documents its links require into one target
// directory, at the same repo-relative paths the links already use. Relative links
// therefore keep resolving exactly as they did in the repository — no rewriting, no
// mirror prefix — and the resulting root is a single ancestor a sandbox can bind.
//
// The verification rule is the guarantee: every instruction link in every
// materialized file must resolve inside the root. An instruction link that escapes
// is a refusal, not a warning. An instruction is a Markdown document; a link to any
// other file is a citation the role invokes or quotes at run time.
package materialize

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/ayode-institute/hartebeest/internal/lifecycle"
)

// ErrMaterialize classifies every root Hartebeest refuses to build.
var ErrMaterialize = errors.New("instruction root refused")

// maxFiles bounds one root so a recursive link cannot exhaust the disk.
const maxFiles = 2000

// linkPattern finds Markdown link targets.
var linkPattern = regexp.MustCompile(`\]\(([^\s)#]+)(?:#[^\s)]*)?\)`)

// File records one materialized document.
type File struct {
	Path   string `json:"path"`
	Source string `json:"source"`
	SHA256 string `json:"sha256"`
}

// Manifest is the root's own record of what it contains and where it came from.
type Manifest struct {
	Version int    `json:"version"`
	Role    string `json:"role"`
	Files   []File `json:"files"`
}

// Options selects what to build.
type Options struct {
	// Role is the agent the root is built for; it must own the packet.
	Role string
	// Packet is the role tree, normally <repo>/agents/<role>.
	Packet string
	// Pool is the shared document root whose documents may be pulled in,
	// normally <repo>/docs/instructions.
	Pool string
	// Root is the directory to create. It must be empty or absent.
	Root string
	// IncludeReferences also copies links the dependency inventory classifies as
	// informational. Off by default: references are not instructions.
	IncludeReferences bool
}

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrMaterialize, fmt.Sprintf(format, args...))
}

// Build materializes the root and returns its manifest.
func Build(opts Options) (*Manifest, error) {
	if strings.TrimSpace(opts.Role) == "" || strings.TrimSpace(opts.Packet) == "" ||
		strings.TrimSpace(opts.Pool) == "" || strings.TrimSpace(opts.Root) == "" {
		return nil, refuse("role, packet, pool and root are all required")
	}
	packet, err := filepath.Abs(opts.Packet)
	if err != nil {
		return nil, refuse("packet: %v", err)
	}
	pool, err := filepath.Abs(opts.Pool)
	if err != nil {
		return nil, refuse("pool: %v", err)
	}
	root, err := filepath.Abs(opts.Root)
	if err != nil {
		return nil, refuse("root: %v", err)
	}
	if isWithin(packet, root) || isWithin(pool, root) {
		return nil, refuse("root %q must not contain the packet or the pool", opts.Root)
	}
	repo := filepath.Dir(filepath.Dir(packet)) // <repo>/agents/<role>
	if !filepath.IsAbs(repo) {
		return nil, refuse("cannot derive the repository root from packet %q", opts.Packet)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, refuse("root: %v", err)
	}

	// Informational links are not instructions: the dependency inventory says which
	// links are references, and those are not materialized.
	references, err := referencesOf(packet, repo)
	if err != nil {
		return nil, err
	}

	queue := []string{}
	seen := map[string]bool{}
	var files []File
	enqueue := func(path string) error {
		if seen[path] {
			return nil
		}
		seen[path] = true
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return refuse("%s is not a readable file", path)
		}
		rel, err := filepath.Rel(repo, path)
		if err != nil || strings.HasPrefix(rel, "..") {
			return refuse("%s is outside the repository", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return refuse("%s: %v", path, err)
		}
		target := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return refuse("%s: %v", rel, err)
		}
		mode := os.FileMode(0o644)
		if lifecycle.IsScript(filepath.Base(path)) && filepath.Dir(path) == packet {
			mode = 0o755
		}
		if err := os.WriteFile(target, data, mode); err != nil {
			return refuse("%s: %v", rel, err)
		}
		if err := os.Chmod(target, mode); err != nil {
			return refuse("%s: %v", rel, err)
		}
		sum := sha256.Sum256(data)
		files = append(files, File{Path: filepath.ToSlash(rel), Source: path, SHA256: hex.EncodeToString(sum[:])})
		if strings.HasSuffix(path, ".md") {
			queue = append(queue, path)
		}
		if len(files) > maxFiles {
			return refuse("root exceeds %d files", maxFiles)
		}
		return nil
	}

	markdown, err := markdownFiles(packet)
	if err != nil {
		return nil, err
	}
	for _, path := range markdown {
		if err := enqueue(path); err != nil {
			return nil, err
		}
	}
	for _, name := range lifecycle.ScriptNames {
		path := filepath.Join(packet, name)
		info, statErr := os.Lstat(path)
		if os.IsNotExist(statErr) {
			continue
		}
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, refuse("lifecycle script %s must be a regular file, not a symlink", name)
		}
		if err := enqueue(path); err != nil {
			return nil, err
		}
	}
	// Walk the queue; every required link either stays inside the packet (already
	// copied) or names a document in the pool, which is copied at its own
	// repo-relative path. An informational link is skipped wherever it points.
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		data, err := os.ReadFile(current)
		if err != nil {
			return nil, refuse("%s: %v", current, err)
		}
		for _, target := range links(data) {
			resolved := filepath.Join(filepath.Dir(current), target)
			if isWithin(packet, resolved) {
				continue // part of the role tree, already materialized
			}
			// An instruction is a Markdown document. A link to a script, a schema or
			// any other file is a citation: the role invokes or quotes it at run time,
			// it is never part of the reading material, and it may live anywhere in
			// the repository.
			if filepath.Ext(resolved) != ".md" {
				continue
			}
			// An informational link is not an instruction: it is neither copied nor
			// required to live in the pool. The inventory says which links those are,
			// and a role may cite a rationale document that lives elsewhere in the
			// repository without that citation becoming part of its instructions.
			if rel, relErr := filepath.Rel(repo, resolved); relErr == nil && references[filepath.ToSlash(rel)] && !opts.IncludeReferences {
				continue // an informational link, not an instruction
			}
			if !isWithin(pool, resolved) {
				return nil, refuse("%s links outside the packet and the pool: %s", current, target)
			}
			if err := enqueue(resolved); err != nil {
				return nil, err
			}
		}
	}
	if err := verify(root, references); err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	manifest := &Manifest{Version: 1, Role: opts.Role, Files: files}
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, refuse("%v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "manifest.json"), append(encoded, '\n'), 0o644); err != nil {
		return nil, refuse("manifest: %v", err)
	}
	return manifest, nil
}

// verify is the guarantee: every link in every markdown file resolves inside the root.
func verify(root string, references map[string]bool) error {
	var escape error
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".md") {
			return err
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		for _, target := range links(data) {
			resolved := filepath.Join(filepath.Dir(path), target)
			if filepath.Ext(resolved) != ".md" {
				continue // a citation of a script or other file, not an instruction
			}
			inside := isWithin(root, resolved)
			if info, statErr := os.Stat(resolved); (statErr != nil || !info.Mode().IsRegular()) && inside {
				// A link the inventory classifies as informational is allowed to point
				// outside the root; it is a reference, not an instruction.
				if rel, relErr := filepath.Rel(root, resolved); relErr == nil && references[filepath.ToSlash(rel)] {
					continue
				}
				fileRel, _ := filepath.Rel(root, path)
				escape = refuse("%s links to a missing document: %s", fileRel, target)
				return escape
			}
			if !inside {
				fileRel, _ := filepath.Rel(root, path)
				escape = refuse("%s links outside the root: %s", fileRel, target)
				return escape
			}
		}
		return nil
	})
	if err != nil {
		if escape != nil {
			return escape
		}
		return refuse("verify: %v", err)
	}
	return nil
}

// referencesOf reads the role's dependency inventory and returns the repo-relative
// targets it classifies as informational references.
func referencesOf(packet, repo string) (map[string]bool, error) {
	data, err := os.ReadFile(filepath.Join(packet, "instruction-dependencies.json"))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, refuse("instruction-dependencies.json: %v", err)
	}
	var doc struct {
		Documents map[string]struct {
			References map[string]json.RawMessage `json:"references"`
		} `json:"documents"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, refuse("instruction-dependencies.json: %v", err)
	}
	targets := map[string]bool{}
	for _, entry := range doc.Documents {
		for target := range entry.References {
			targets[target] = true
		}
	}
	return targets, nil
}

func markdownFiles(dir string) ([]string, error) {
	var paths []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && strings.HasSuffix(path, ".md") {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return nil, refuse("packet %q: %v", dir, err)
	}
	sort.Strings(paths)
	return paths, nil
}

func links(data []byte) []string {
	var targets []string
	for _, match := range linkPattern.FindAllSubmatch(data, -1) {
		target := string(match[1])
		if strings.Contains(target, ":") {
			continue // an absolute URL, not a repository path
		}
		targets = append(targets, target)
	}
	return targets
}

func isWithin(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
