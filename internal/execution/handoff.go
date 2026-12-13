// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

// A handoff is the brief a step writes for the phase its evidence routes to.
//
// It exists because a downstream phase should not have to explore in order to
// discover what its predecessor established. It is deliberately BOUNDED — a
// brief, not a transcript — and it is DATA, not authority: it may tell the next
// phase what is now true and what not to reopen, but it can never waive a
// precondition, close a finding, or decide anything the next phase owns.
// The limits are stated in the step prompt and must be mutually consistent: an
// earlier 8 KiB total beside per-field limits that summed to ~20 KiB invited a
// brief the total then refused (a live run stopped at 8,668 bytes).
const (
	// Raised from 16 KiB with the rest of the payload limits, and again to 48 KiB
	// when the per-entry limit moved to 512 characters: a brief is prose, and
	// refusing a step over its length discards the work the brief describes. The
	// per-field maxima below sum to 34,624 characters, so they still fit here.
	maxHandoffBytes = 48 << 10
	// maxHandoffSummary bounds the brief the next phase reads. It was 1000, and a
	// planner revising an eleven-finding review wrote 1,034 bytes and lost a
	// seventeen-minute step to a limit that the whole handoff already bounds at
	// maxHandoffBytes. The number is a budget for prose, not a correctness
	// invariant: a brief twice this size is verbose, not wrong, and refusing the
	// step over it discards the work the brief describes.
	// Measured in characters, not bytes: the prompt promises characters, and a
	// summary full of multi-byte punctuation would otherwise be refused while
	// inside the stated budget. Raised with the other payload limits.
	maxHandoffSummary = 8000
	maxHandoffEntries = 8
	// maxHandoffEntryChars bounds one list entry and one artifact "why". It was
	// 200, unnamed and unexplained, and a 233-character yoursToDecide entry
	// stopped a two-and-a-half-hour review (#4117) - 33 characters over a limit
	// that is a prose budget, not a capacity: the whole brief is already bounded
	// by maxHandoffBytes. It is measured in characters, and the prompt and the
	// refusal both say characters.
	maxHandoffEntryChars = 512
	maxHandoffReads      = 6
)

// HandoffRef names one artifact the next phase should read, and why.
type HandoffRef struct {
	Artifact string `json:"artifact"`
	Why      string `json:"why,omitempty"`
	Range    string `json:"range,omitempty"`
}

// Handoff is the brief one phase leaves for the phase its evidence routes to.
type Handoff struct {
	To      string `json:"to"`
	For     string `json:"for"`
	Summary string `json:"summary"`

	NowTrue []string `json:"nowTrue,omitempty"`
	Must    []string `json:"must,omitempty"`
	MustNot []string `json:"mustNot,omitempty"`

	Read    []HandoffRef `json:"read,omitempty"`
	NotRead []HandoffRef `json:"doNotRead,omitempty"`

	Settled []string `json:"alreadySettled,omitempty"`
	Yours   []string `json:"yoursToDecide,omitempty"`
}

// parseHandoff decodes and bounds one step's brief. An absent member is not an
// error — a machine whose states need no brief stays usable — but a present one
// must be a brief, not a transcript.
func parseHandoff(raw json.RawMessage, resolve func(string) (string, error)) (*Handoff, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	if len(raw) > maxHandoffBytes {
		return nil, fmt.Errorf("%w: handoff is %d bytes; the limit is %d — trim the lists or the artifact references",
			ErrExecution, len(raw), maxHandoffBytes)
	}
	var handoff Handoff
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&handoff); err != nil {
		return nil, fmt.Errorf("%w: handoff: %v", ErrExecution, err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: handoff has trailing content", ErrExecution)
	}
	if handoff.To == "" || handoff.For == "" {
		return nil, fmt.Errorf("%w: handoff must name the state it addresses (to) and the agent it is for (for)", ErrExecution)
	}
	if summary := utf8.RuneCountInString(handoff.Summary); summary == 0 || summary > maxHandoffSummary {
		return nil, fmt.Errorf("%w: handoff summary must be 1..%d characters", ErrExecution, maxHandoffSummary)
	}
	for name, values := range map[string][]string{
		"nowTrue": handoff.NowTrue, "must": handoff.Must, "mustNot": handoff.MustNot,
		"alreadySettled": handoff.Settled, "yoursToDecide": handoff.Yours,
	} {
		if len(values) > maxHandoffEntries {
			return nil, fmt.Errorf("%w: handoff %s carries %d entries; the limit is %d",
				ErrExecution, name, len(values), maxHandoffEntries)
		}
		for _, value := range values {
			if utf8.RuneCountInString(value) > maxHandoffEntryChars {
				return nil, fmt.Errorf("%w: handoff %s entry is %d characters; the limit is %d",
					ErrExecution, name, utf8.RuneCountInString(value), maxHandoffEntryChars)
			}
		}
	}
	for _, refs := range []*[]HandoffRef{&handoff.Read, &handoff.NotRead} {
		*refs = dedupeRefs(*refs)
		if len(*refs) > maxHandoffReads {
			return nil, fmt.Errorf("%w: handoff names %d artifacts; the limit is %d", ErrExecution, len(*refs), maxHandoffReads)
		}
		// A handoff reference is ADVICE to the next phase; the step's own proof is the
		// evidence list, which is checked separately and strictly. So a reference that
		// does not resolve to an existing regular file is DROPPED, not fatal: dropping
		// it costs the next phase one hint, while refusing the handoff costs the step
		// the whole step. A reviewer cited its own instance directory — a directory, not
		// a file — after finishing a review whose verdict was complete, and the refusal
		// discarded forty minutes of work over a reference nobody needed.
		kept := (*refs)[:0]
		for _, ref := range *refs {
			if ref.Artifact == "" {
				return nil, fmt.Errorf("%w: handoff artifact reference is empty", ErrExecution)
			}
			if utf8.RuneCountInString(ref.Why) > maxHandoffEntryChars {
				return nil, fmt.Errorf("%w: handoff artifact %q has a %d-character reason; the limit is %d",
					ErrExecution, ref.Artifact, utf8.RuneCountInString(ref.Why), maxHandoffEntryChars)
			}
			resolved, err := resolve(ref.Artifact)
			if err != nil {
				continue
			}
			ref.Artifact = resolved
			kept = append(kept, ref)
		}
		*refs = kept
	}
	return &handoff, nil
}

// dedupeRefs keeps the first mention of an artifact. A brief that names the same
// file twice wastes its budget but says nothing false, so it is normalised
// rather than refused.
func dedupeRefs(refs []HandoffRef) []HandoffRef {
	seen := make(map[string]bool, len(refs))
	kept := refs[:0]
	for _, ref := range refs {
		if seen[ref.Artifact] {
			continue
		}
		seen[ref.Artifact] = true
		kept = append(kept, ref)
	}
	return kept
}

// checkHandoffTarget refuses a brief addressed to a phase this evidence does not
// route to. A brief nobody will read means the step's stated outcome and its
// routing evidence disagree — exactly the defect the graph model exists to catch.
func checkHandoffTarget(handoff *Handoff, decision string, document *machine.Machine) error {
	if handoff == nil {
		return nil
	}
	if handoff.To != decision {
		return fmt.Errorf("%w: handoff addresses %q, but this evidence routes to %q",
			ErrExecution, handoff.To, decision)
	}
	state, ok := document.States[handoff.To]
	if !ok {
		return fmt.Errorf("%w: handoff addresses undeclared state %q", ErrExecution, handoff.To)
	}
	for _, agent := range state.Agents {
		if agent == handoff.For {
			return nil
		}
	}
	return fmt.Errorf("%w: handoff is for agent %q, which state %q does not admit (%s)",
		ErrExecution, handoff.For, handoff.To, strings.Join(state.Agents, ", "))
}

// requireBrief enforces a machine that makes every non-terminal step leave a
// brief. A terminal state has no phase to address, so it owes none.
func requireBrief(required bool, handoff *Handoff, terminal bool) error {
	if required && handoff == nil && !terminal {
		return fmt.Errorf("%w: this machine requires a handoff brief for every non-terminal step, and none was produced", ErrExecution)
	}
	return nil
}

// resolveInRoots resolves a brief's artifact reference. A relative reference is
// tried against the run directory and the checkout; an absolute one is accepted
// as given when it is a regular file. The bound that matters is that the file
// exists — a brief pointing at a directory or a typo must stop the route — not
// that it sits under one particular root: the plan under review legitimately
// lives in a per-issue worktree that the run was never told about.
func resolveInRoots(roots ...string) func(string) (string, error) {
	cleaned := make([]string, 0, len(roots))
	for _, root := range roots {
		if absolute, err := filepath.Abs(root); err == nil {
			cleaned = append(cleaned, absolute)
		}
	}
	return func(reference string) (string, error) {
		candidates := []string{reference}
		if !filepath.IsAbs(reference) {
			for _, root := range cleaned {
				candidates = append(candidates, filepath.Join(root, reference))
			}
		}
		for _, candidate := range candidates {
			absolute, err := filepath.Abs(candidate)
			if err != nil {
				continue
			}
			if info, statErr := os.Stat(absolute); statErr == nil && info.Mode().IsRegular() {
				return absolute, nil
			}
		}
		return "", fmt.Errorf("not an existing regular file")
	}
}
