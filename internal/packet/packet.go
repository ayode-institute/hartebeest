// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package packet reads one instruction packet: a directory holding a
// manifest.json in Blesbok's version-1 instruction schema plus the files it
// names.
//
// The schema is Blesbok's (runstore.Instructions) and Blesbok remains its
// authority: it validates the closure, records Git provenance and redaction, and
// copies the bytes a run actually used. Hartebeest reads the same document for
// the three facts it needs before it dares start a process:
//
//   - the packet belongs to the agent it is filed under (manifest role),
//   - the packet contains a role.md, so that binding is provable,
//   - every file it names is a declared hash inside its own directory, so a
//     packet cannot pull in another role's material.
//
// A packet is the unit of per-agent instructions. Hartebeest never computes a
// closure of its own and never writes a manifest; that selection belongs to the
// packet generator that produced this directory.
package packet

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ErrPacket classifies every packet Hartebeest refuses.
var ErrPacket = errors.New("instruction packet refused")

// ManifestName is the only manifest file name a packet may use.
const ManifestName = "manifest.json"

// RoleFile is the file every packet must declare, so the manifest's role can be
// checked against bytes that actually exist.
const RoleFile = "role.md"

// The role contract. A role that declares any of these declares all of them:
// preconditions say when the agent may begin, postconditions say when its work is
// complete, and invariants say what it may tolerate while working.
const (
	PreconditionsFile  = "preconditions.md"
	PostconditionsFile = "postconditions.md"
	InvariantsFile     = "invariants.md"
)

// ContractFiles is the contract triple, in the order a reader expects it.
var ContractFiles = []string{PreconditionsFile, PostconditionsFile, InvariantsFile}

// maxManifestBytes bounds the manifest document.
const maxManifestBytes = 4 << 20

// File is one declared instruction file.
type File struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Source is one declared source root.
type Source struct {
	ID       string `json:"id"`
	Root     string `json:"root"`
	Revision string `json:"revision,omitempty"`
	Dirty    bool   `json:"dirty"`
}

// Reference is one declared instruction edge.
type Reference struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Manifest is Blesbok's version-1 instruction manifest, read strictly.
type Manifest struct {
	Version     int         `json:"version"`
	Role        string      `json:"role"`
	Sources     []Source    `json:"sources"`
	Entrypoints []string    `json:"entrypoints"`
	Order       []string    `json:"order"`
	Files       []File      `json:"files"`
	References  []Reference `json:"references"`
}

// Packet is one validated instruction packet.
type Packet struct {
	dir      string
	manifest Manifest
	// digests maps the manifest-relative path to the SHA-256 of the bytes on
	// disk, so a caller can compare a declared hash without re-reading.
	digests map[string]string
}

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrPacket, fmt.Sprintf(format, args...))
}

// Load reads and validates the packet rooted at dir.
func Load(dir string) (*Packet, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, refuse("packet directory is required")
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, refuse("packet directory %q: %v", dir, err)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil, refuse("packet directory %q is not a readable directory", dir)
	}
	manifestPath := filepath.Join(root, ManifestName)
	raw, err := readBounded(manifestPath, maxManifestBytes)
	if err != nil {
		return nil, refuse("packet %q: cannot read %s: %v", dir, ManifestName, err)
	}
	var manifest Manifest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		return nil, refuse("packet %q: %s is not a valid manifest: %v", dir, ManifestName, err)
	}
	if err := expectEnd(decoder); err != nil {
		return nil, refuse("packet %q: %s: %v", dir, ManifestName, err)
	}
	if manifest.Version != 1 {
		return nil, refuse("packet %q: manifest version must be 1", dir)
	}
	if strings.TrimSpace(manifest.Role) == "" {
		return nil, refuse("packet %q: manifest must name its role", dir)
	}
	if len(manifest.Files) == 0 || len(manifest.Entrypoints) == 0 {
		return nil, refuse("packet %q: manifest must declare files and entrypoints", dir)
	}
	digests, err := hashFiles(root, manifest)
	if err != nil {
		return nil, fmt.Errorf("packet %q: %w", dir, err)
	}
	if _, ok := roleDigest(manifest, digests); !ok {
		return nil, refuse("packet %q: manifest must declare %s so its role is provable", dir, RoleFile)
	}
	return &Packet{dir: root, manifest: manifest, digests: digests}, nil
}

// Dir is the packet's absolute directory.
func (p *Packet) Dir() string { return p.dir }

// ManifestPath is the absolute path of the manifest a launcher consumes.
func (p *Packet) ManifestPath() string { return filepath.Join(p.dir, ManifestName) }

// Role is the role the manifest declares.
func (p *Packet) Role() string { return p.manifest.Role }

// Manifest returns the parsed manifest.
func (p *Packet) Manifest() Manifest { return p.manifest }

// RoleDigest reports the SHA-256 of the packet's role.md.
func (p *Packet) RoleDigest() (string, bool) {
	return roleDigest(p.manifest, p.digests)
}

// Digest reports the SHA-256 the packet declares for a manifest-relative path.
func (p *Packet) Digest(path string) (string, bool) {
	digest, ok := p.digests[filepath.ToSlash(path)]
	return digest, ok
}

// Files lists the manifest-relative paths the packet declares, in order.
func (p *Packet) Files() []string {
	paths := make([]string, 0, len(p.manifest.Files))
	for _, file := range p.manifest.Files {
		paths = append(paths, file.Path)
	}
	return paths
}

func roleDigest(manifest Manifest, digests map[string]string) (string, bool) {
	for _, file := range manifest.Files {
		if file.Path == RoleFile {
			return digests[RoleFile], true
		}
	}
	return "", false
}

// resolveSources checks that every declared source root stays inside the packet.
// A root outside it would let the manifest borrow another role's files, which
// contradicts "one agent, one role definition".
func resolveSources(root string, sources []Source) (map[string]string, error) {
	roots := map[string]string{}
	for _, source := range sources {
		if strings.TrimSpace(source.ID) == "" {
			return nil, refuse("every source needs an id")
		}
		if _, duplicate := roots[source.ID]; duplicate {
			return nil, refuse("source id %q is declared twice", source.ID)
		}
		candidate := source.Root
		if candidate == "" {
			candidate = "."
		}
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(root, candidate)
		}
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			return nil, refuse("source %q root %q: %v", source.ID, source.Root, err)
		}
		if !contains(root, resolved) {
			return nil, refuse("source %q root %q resolves outside the packet directory", source.ID, source.Root)
		}
		roots[source.ID] = resolved
	}
	return roots, nil
}

func hashFiles(root string, manifest Manifest) (map[string]string, error) {
	sources, err := resolveSources(root, manifest.Sources)
	if err != nil {
		return nil, err
	}
	digests := map[string]string{}
	for _, file := range manifest.Files {
		clean := filepath.Clean(file.Path)
		if filepath.IsAbs(clean) {
			return nil, refuse("file %q must be a relative path", file.Path)
		}
		if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return nil, refuse("file %q escapes the packet directory", file.Path)
		}
		base := root
		if file.Source != "" {
			found, ok := sources[file.Source]
			if !ok {
				return nil, refuse("file %q names undeclared source %q", file.Path, file.Source)
			}
			base = found
		}
		candidate := filepath.Join(base, file.Path)
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			return nil, refuse("file %q: %v", file.Path, err)
		}
		if !contains(root, resolved) {
			return nil, refuse("file %q resolves outside the packet directory", file.Path)
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.Mode().IsRegular() {
			return nil, refuse("file %q is not a regular file", file.Path)
		}
		data, err := readBounded(resolved, 8<<20)
		if err != nil {
			return nil, refuse("file %q: %v", file.Path, err)
		}
		sum := sha256.Sum256(data)
		actual := hex.EncodeToString(sum[:])
		if !strings.EqualFold(strings.TrimSpace(file.SHA256), actual) {
			return nil, refuse("file %q: declared sha256 does not match the bytes on disk", file.Path)
		}
		digests[filepath.ToSlash(file.Path)] = actual
	}
	return digests, nil
}

func contains(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func readBounded(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("file exceeds %d bytes", limit)
	}
	return os.ReadFile(path)
}

func expectEnd(decoder *json.Decoder) error {
	var trailing json.RawMessage
	err := decoder.Decode(&trailing)
	switch {
	case err == nil:
		return errors.New("manifest contains more than one JSON document")
	case errors.Is(err, io.EOF):
		return nil
	default:
		return fmt.Errorf("unreadable trailing content: %v", err)
	}
}
