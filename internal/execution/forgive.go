// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// ForgiveOptions names one stop to exonerate.
type ForgiveOptions struct {
	RunDir string
	StepID string
	Reason string
}

// ErrForgive reports a stop that cannot be exonerated.
var ErrForgive = errors.New("forgive refused")

// Forgive records that a stop was the harness's fault rather than the work's.
//
// A budget that counts the harness's own defects is a budget that abandons good
// work: `plan-reviewed` spent all six of its visits on a plan that three reviews in
// a row had narrowed to one open question, and two of those six were a router
// reading a field the prompt never named and a parser refusing a well-formed reply
// for its opening sentence. Neither was the planner's or the reviewer's doing.
//
// The stop stays in the journal. This appends an `exonerated` entry that names it,
// the state it belongs to, and why — so the run's history is not rewritten, the
// reason is on the record, and replay can stop charging the state for it. Nothing
// here inspects the stop: an operator decides, and the decision is auditable.
func Forgive(ctx context.Context, options ForgiveOptions) (string, error) {
	if strings.TrimSpace(options.RunDir) == "" {
		return "", fmt.Errorf("%w: no run directory", ErrForgive)
	}
	if strings.TrimSpace(options.StepID) == "" {
		return "", fmt.Errorf("%w: no step to exonerate", ErrForgive)
	}
	if strings.TrimSpace(options.Reason) == "" {
		return "", fmt.Errorf("%w: an exoneration must say why; a silent one is indistinguishable from an accounting trick", ErrForgive)
	}
	planning, err := loadPlanning(options.RunDir)
	if err != nil {
		return "", err
	}
	journalPath := filepath.Join(options.RunDir, "journal.jsonl")
	existing, err := OpenJournalRead(journalPath)
	if err != nil {
		return "", fmt.Errorf("%w: the journal cannot be read: %v", ErrForgive, err)
	}
	found := false
	state := ""
	forgiven := map[string]bool{}
	for _, entry := range existing.Entries() {
		if entry.Outcome == "exonerated" {
			forgiven[entry.StepID] = true
			continue
		}
		if entry.StepID == options.StepID && entry.Outcome == "stopped" {
			found = true
			state = entry.State
		}
	}
	if !found {
		return "", fmt.Errorf("%w: step %q has no stop in this run", ErrForgive, options.StepID)
	}
	if forgiven[options.StepID] {
		return "", fmt.Errorf("%w: step %q has already been exonerated", ErrForgive, options.StepID)
	}
	journal, err := OpenJournal(journalPath)
	if err != nil {
		return "", fmt.Errorf("%w: the run still holds its journal; stop it before exonerating a stop: %v", ErrForgive, err)
	}
	defer journal.Close()
	entry := Entry{
		RunID: planning.RunID, StepID: options.StepID, State: state,
		Outcome: "exonerated", Reason: options.Reason,
		At: time.Now().UTC().Format(time.RFC3339Nano),
	}
	if err := journal.Append(entry); err != nil {
		return "", fmt.Errorf("%w: %v", ErrForgive, err)
	}
	return state, nil
}
