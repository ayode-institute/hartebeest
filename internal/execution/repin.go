// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ayode-institute/hartebeest/internal/config"
)

// ErrRepin reports a run whose frozen inputs cannot be re-recorded.
var ErrRepin = errors.New("repin refused")

// RepinOptions names one authorised change to a run's frozen inputs.
type RepinOptions struct {
	RunDir string
	Reason string
}

// Repin re-records the digest of every input that has changed since the route was
// planned, and names them.
//
// A run freezes the inputs it was planned against — the machine, the projection, the
// prompt — and refuses to resume if any of them moves. That refusal is right: a run
// that silently resumes against a different contract is not the run that was
// accepted. But an operator can change a frozen input deliberately, and the run then
// has no way to say so. Raising a machine's `maxVisits` is exactly that: a recorded,
// reasoned change, after which the run could only be abandoned for having been
// judged.
//
// So this corrects the record by addition, as `forgive` does for a stop: the digests
// are re-recorded, the journal gains one entry naming what changed and why, and
// nothing about the old values is lost — they are in the entry.
func Repin(ctx context.Context, options RepinOptions) ([]string, error) {
	if strings.TrimSpace(options.RunDir) == "" {
		return nil, fmt.Errorf("%w: no run directory", ErrRepin)
	}
	if strings.TrimSpace(options.Reason) == "" {
		return nil, fmt.Errorf("%w: a repin must say why; a silent one is indistinguishable from a broken freeze", ErrRepin)
	}
	planning, err := loadPlanning(options.RunDir)
	if err != nil {
		return nil, err
	}
	inputsPath := filepath.Join(options.RunDir, "inputs.json")
	raw, err := os.ReadFile(inputsPath)
	if err != nil {
		return nil, fmt.Errorf("%w: the run records no inputs: %v", ErrRepin, err)
	}
	var manifest manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("%w: the inputs record is not readable: %v", ErrRepin, err)
	}
	// Three inputs live outside the run directory, and the verifier hashes the
	// source the plan names rather than the run's copy: the configuration, the
	// projection derived from it, and the machine. Reading the run's copy for any
	// of them reports "nothing changed" about a run that cannot start.
	var configuration *config.Config
	if manifestNamesConfiguration(manifest) {
		configuration, err = config.Load(planning.ConfigPath)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrRepin, err)
		}
	}
	changed := []string{}
	detail := []string{}
	for index := range manifest.Inputs {
		input := &manifest.Inputs[index]
		body, err := frozenInput(options.RunDir, *input, planning, configuration)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(body)
		digest := hex.EncodeToString(sum[:])
		if digest == input.SHA256 {
			continue
		}
		changed = append(changed, input.Name)
		detail = append(detail, fmt.Sprintf("%s %s -> %s", input.Name, input.SHA256, digest))
		input.SHA256 = digest
		input.Bytes = int64(len(body))
		// The digest now describes the live source. The run also holds a copy of
		// that source, and a launcher reads the copy: leaving it stale is
		// evidence that disagrees with itself.
		if err := refreshFrozenCopy(options.RunDir, *input, body); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrRepin, err)
		}
	}
	// The route names the machine by digest, and route loading refuses a machine that
	// does not match it (R2). That check is right — a route is an answer to a specific
	// contract — so a machine that moved deliberately has to be re-named in the route
	// as well, in the same recorded act. The route's own steps and edges are untouched:
	// what changed is the bound the machine carries, which the route does not repeat.
	// This runs whether or not the manifest still disagrees, because a first pass may
	// have updated the manifest and left the route naming the old machine.
	routePath := filepath.Join(options.RunDir, "route.accepted.json")
	if planning.MachinePath != "" {
		if body, err := os.ReadFile(routePath); err == nil {
			var document struct {
				Machine struct {
					SHA256 string `json:"sha256"`
				} `json:"machine"`
			}
			if json.Unmarshal(body, &document) == nil && document.Machine.SHA256 != "" {
				machineBytes, err := os.ReadFile(planning.MachinePath)
				if err != nil {
					return nil, fmt.Errorf("%w: the machine cannot be read: %v", ErrRepin, err)
				}
				sum := sha256.Sum256(machineBytes)
				fresh := hex.EncodeToString(sum[:])
				if document.Machine.SHA256 != fresh {
					updated := strings.Replace(string(body), document.Machine.SHA256, fresh, 1)
					if err := os.WriteFile(routePath, []byte(updated), 0o600); err != nil {
						return nil, fmt.Errorf("%w: the accepted route cannot be written: %v", ErrRepin, err)
					}
					detail = append(detail, fmt.Sprintf("route.accepted.json machine.sha256 %s -> %s", document.Machine.SHA256, fresh))
					routeSum := sha256.Sum256([]byte(updated))
					for index := range manifest.Inputs {
						if manifest.Inputs[index].Name != "route.accepted.json" {
							continue
						}
						manifest.Inputs[index].SHA256 = hex.EncodeToString(routeSum[:])
						manifest.Inputs[index].Bytes = int64(len(updated))
						// The frozen copy under inputs/ is the snapshot the
						// manifest records; the root copy is what execution reads.
						// A repin updates both or the evidence and its digest
						// disagree.
						if path := manifest.Inputs[index].Path; path != "" && path != "route.accepted.json" {
							if err := os.WriteFile(filepath.Join(options.RunDir, path), []byte(updated), 0o600); err != nil {
								return nil, fmt.Errorf("%w: the frozen route cannot be written: %v", ErrRepin, err)
							}
						}
					}
				}
			}
		}
	}
	if len(detail) == 0 {
		return nil, nil
	}
	sort.Strings(changed)
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRepin, err)
	}
	if err := os.WriteFile(inputsPath, append(encoded, '\n'), 0o600); err != nil {
		return nil, fmt.Errorf("%w: the inputs record cannot be written: %v", ErrRepin, err)
	}
	journal, err := OpenJournal(filepath.Join(options.RunDir, "journal.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("%w: the run still holds its journal; stop it before re-pinning: %v", ErrRepin, err)
	}
	defer journal.Close()
	entry := Entry{
		RunID: planning.RunID, Outcome: "repinned",
		Reason: options.Reason + " | " + strings.Join(detail, "; "),
		At:     time.Now().UTC().Format(time.RFC3339Nano),
	}
	if err := journal.Append(entry); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRepin, err)
	}
	return detail, nil
}

// externalInputs are the inputs a run reads from outside itself. For these the
// recorded bytes come from the source the plan names, and the run's file is a
// copy of them.
var externalInputs = map[string]bool{
	"agents.authored.json":   true,
	"agents.projection.json": true,
	"machine.json":           true,
}

// refreshFrozenCopy writes the bytes a repin just digested to the run's copy,
// when the input is one the run reads from outside. A digest that describes the
// live source while the copy still holds the old bytes is a record that
// contradicts itself, and the copy is what a launcher consumes.
func refreshFrozenCopy(runDir string, input inputRecord, body []byte) error {
	if !externalInputs[input.Name] {
		return nil
	}
	if filepath.IsAbs(inputPath(input)) {
		// The record names the source itself, so the run holds no copy of it.
		return nil
	}
	target := filepath.Join(runDir, inputPath(input))
	rel, err := filepath.Rel(runDir, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("the recorded copy %q leaves the run directory", input.Path)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	return os.WriteFile(target, body, 0o600)
}

// manifestNamesConfiguration reports whether the plan froze the configuration or
// the projection derived from it, which is the only reason a repin has to load
// the document: a run that names neither needs no configuration to be corrected.
func manifestNamesConfiguration(record manifest) bool {
	for _, input := range record.Inputs {
		if input.Name == "agents.authored.json" || input.Name == "agents.projection.json" {
			return true
		}
	}
	return false
}

// frozenInput reads the bytes the run's freeze check compares against one
// recorded input. The verifier hashes the source the plan names, not the run's
// copy of it, and three inputs live outside the run directory: the configuration,
// the projection derived from it, and the machine. Everything else is the run's
// own copy.
func frozenInput(runDir string, input inputRecord, planning planningRecord, configuration *config.Config) ([]byte, error) {
	name := input.Name
	switch name {
	case "agents.authored.json", "agents.projection.json":
		if configuration == nil {
			return nil, fmt.Errorf("%w: the plan names no readable configuration", ErrRepin)
		}
		if name == "agents.authored.json" {
			return configuration.Raw(), nil
		}
		projection, err := configuration.Projection()
		if err != nil {
			return nil, fmt.Errorf("%w: the configuration projects no document: %v", ErrRepin, err)
		}
		return projection, nil
	case "machine.json":
		if planning.MachinePath != "" {
			body, err := os.ReadFile(planning.MachinePath)
			if err != nil {
				return nil, fmt.Errorf("%w: the machine cannot be read: %v", ErrRepin, err)
			}
			return body, nil
		}
	}
	body, err := os.ReadFile(filepath.Join(runDir, inputPath(input)))
	if err != nil {
		return nil, fmt.Errorf("%w: input %s cannot be read: %v", ErrRepin, name, err)
	}
	return body, nil
}
