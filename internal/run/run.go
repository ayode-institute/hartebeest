// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package run owns one planning run directory: the frozen inputs and their
// digests, the launch envelope, the planner's reply, and either the accepted
// route or the refusal record.
//
// Nothing is "repaired" here. A write either lands atomically and is recorded
// in the manifest, or it is refused; the run directory is the evidence a later
// reviewer reads, so it never contains a partial artifact presented as whole.
package run

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrRun classifies every run-directory refusal.
var ErrRun = errors.New("run directory refused")

// MaxArtifactBytes bounds one artifact. The route document has its own 1 MiB
// bound; this one also covers the frozen configuration and catalog.
const MaxArtifactBytes = 8 << 20

var artifactName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// Input is one frozen artifact, recorded by digest rather than by pathname
// alone: a later run that reads a different file cannot claim the same input.
type Input struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// Manifest is the run's index. It is written last, after every input.
type Manifest struct {
	Version         int     `json:"version"`
	RunID           string  `json:"runId"`
	CreatedAt       string  `json:"createdAt"`
	StateRoot       string  `json:"stateRoot"`
	TargetDirectory string  `json:"targetDirectory"`
	Inputs          []Input `json:"inputs"`
}

// Dir is one run directory. Writes are serialized so the manifest can never
// record two different digests under one name.
type Dir struct {
	mu      sync.Mutex
	path    string
	id      string
	state   string
	target  string
	created time.Time
	inputs  []Input
}

// Create allocates a new run directory under <stateRoot>/runs. The state root
// must lie outside the target checkout: a run never writes into the tree it is
// planning against.
func Create(stateRoot, target string) (*Dir, error) {
	state, err := filepath.Abs(stateRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: state root: %v", ErrRun, err)
	}
	directory, err := CreateIn(filepath.Join(state, "runs"), target)
	if directory != nil {
		directory.state = state
	}
	return directory, err
}

// CreateIn allocates a new run directory directly under parent. It is the
// storage-v2 allocator: the parent is <issue>/logs, so the run's raw directory
// is <issue>/logs/<run-id>.
func CreateIn(parent, target string) (*Dir, error) {
	base, err := filepath.Abs(parent)
	if err != nil {
		return nil, fmt.Errorf("%w: run parent: %v", ErrRun, err)
	}
	checkout, err := filepath.Abs(target)
	if err != nil {
		return nil, fmt.Errorf("%w: cwd: %v", ErrRun, err)
	}
	info, err := os.Stat(checkout)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%w: cwd is not an existing directory", ErrRun)
	}
	if rel, err := filepath.Rel(checkout, base); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("%w: run parent %s is inside the target checkout %s", ErrRun, base, checkout)
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRun, err)
	}
	now := time.Now().UTC()
	id := now.Format("20060102T150405Z") + "-" + randomToken(8)
	path := filepath.Join(base, id)
	if err := os.Mkdir(path, 0700); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRun, err)
	}
	return &Dir{path: path, id: id, state: base, target: checkout, created: now}, nil
}

func randomToken(bytes int) string {
	b := make([]byte, bytes)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// Path is the run directory.
func (d *Dir) Path() string { return d.path }

// ID is the run identifier: UTC timestamp plus an unpredictable suffix.
func (d *Dir) ID() string { return d.id }

// Write records one artifact under name and returns its digest. The write is
// atomic and private; a failed write leaves no partial file behind.
func (d *Dir) Write(name string, data []byte) (Input, error) {
	return d.write("", name, data)
}

// WriteIn records one artifact under a subdirectory of the run, such as the
// storage-v2 inputs snapshot. The manifest records the relative path so a later
// reader can find the bytes without knowing where the plan filed them.
func (d *Dir) WriteIn(subdirectory, name string, data []byte) (Input, error) {
	if !artifactName.MatchString(subdirectory) || subdirectory == ".." || strings.ContainsRune(subdirectory, filepath.Separator) {
		return Input{}, fmt.Errorf("%w: invalid artifact directory %q", ErrRun, subdirectory)
	}
	return d.write(subdirectory, name, data)
}

func (d *Dir) write(subdirectory, name string, data []byte) (Input, error) {
	if !artifactName.MatchString(name) || name == ".." {
		return Input{}, fmt.Errorf("%w: invalid artifact name %q", ErrRun, name)
	}
	if len(data) > MaxArtifactBytes {
		return Input{}, fmt.Errorf("%w: %s is %d bytes; the limit is %d", ErrRun, name, len(data), MaxArtifactBytes)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	directory := d.path
	relative := name
	if subdirectory != "" {
		directory = filepath.Join(d.path, subdirectory)
		relative = filepath.Join(subdirectory, name)
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return Input{}, fmt.Errorf("%w: %v", ErrRun, err)
		}
	}
	temporary := filepath.Join(directory, ".tmp-"+randomToken(8))
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return Input{}, fmt.Errorf("%w: %v", ErrRun, err)
	}
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		os.Remove(temporary)
		return Input{}, fmt.Errorf("%w: %v", ErrRun, err)
	}
	if err := os.Rename(temporary, filepath.Join(directory, name)); err != nil {
		os.Remove(temporary)
		return Input{}, fmt.Errorf("%w: %v", ErrRun, err)
	}
	syncDir(directory)
	sum := sha256.Sum256(data)
	record := Input{Name: name, Path: relative, SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(data))}
	d.inputs = append(d.inputs, record)
	return record, nil
}

// WriteJSON writes one JSON artifact with a trailing newline.
func (d *Dir) WriteJSON(name string, value any) (Input, error) {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return Input{}, fmt.Errorf("%w: %v", ErrRun, err)
	}
	return d.Write(name, append(encoded, '\n'))
}

// Read returns one recorded artifact. It refuses a name the manifest does not
// carry and a file whose bytes no longer match the recorded digest.
func (d *Dir) Read(name string) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var recorded *Input
	for index := range d.inputs {
		if d.inputs[index].Name == name {
			recorded = &d.inputs[index]
			break
		}
	}
	if recorded == nil {
		return nil, fmt.Errorf("%w: %s is not a recorded artifact", ErrRun, name)
	}
	path := recorded.Path
	if path == "" {
		path = recorded.Name
	}
	data, err := os.ReadFile(filepath.Join(d.path, path))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRun, err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != recorded.SHA256 {
		return nil, fmt.Errorf("%w: %s no longer matches its recorded digest", ErrRun, name)
	}
	return data, nil
}

// Manifest is the run's index, sorted by artifact name.
func (d *Dir) Manifest() Manifest {
	d.mu.Lock()
	defer d.mu.Unlock()
	inputs := append([]Input(nil), d.inputs...)
	sort.Slice(inputs, func(i, j int) bool { return inputs[i].Name < inputs[j].Name })
	return Manifest{Version: 1, RunID: d.id, CreatedAt: d.created.Format(time.RFC3339Nano), StateRoot: d.state, TargetDirectory: d.target, Inputs: inputs}
}

// WriteManifest persists the index as inputs.json. It is written after every
// artifact it names.
func (d *Dir) WriteManifest() error {
	manifest := d.Manifest()
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: %v", ErrRun, err)
	}
	if err := os.WriteFile(filepath.Join(d.path, "inputs.json"), append(encoded, '\n'), 0600); err != nil {
		return fmt.Errorf("%w: %v", ErrRun, err)
	}
	return nil
}

func syncDir(path string) {
	if directory, err := os.Open(path); err == nil {
		_ = directory.Sync()
		_ = directory.Close()
	}
}
