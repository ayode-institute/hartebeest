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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// steerSidecarPath is where an out-of-band steer is recorded when the run holds its
// journal — and a live run almost always does, because a live step is when a steer is
// useful. Nothing reads that file but the run itself, which is why it exists: the
// journal has one writer, so the run adopts what was written beside it.
const steerSidecarPath = "steers.jsonl"

// adoptionEvery is how often a live run looks for steers written beside its journal.
// The nudge interval is the run's own heartbeat, so this rides on it rather than
// inventing a second clock.
var adoptionEvery = 60 * time.Second

// AdoptionResult names what a pass adopted, for the caller that reports it.
type AdoptionResult struct {
	Adopted int
}

// adoptSteers folds `steers.jsonl` into the journal.
//
// A steer delivered to a live step cannot be journaled by the process that sent it:
// the run holds the journal's writer lock, and giving the journal a second writer would
// undo the one rule that keeps its history honest. So the sender writes beside it and
// the run adopts what it finds, on its own clock, with the sidecar entry's digest on
// the adopted row. A reader can then see that the row was recorded out of band and
// prove it against the file it came from.
//
// It is idempotent by digest: a crash between appending and removing the file re-adopts
// nothing, because the row is already there with the same digest.
func adoptSteers(journal *Journal, journalPath, runDir string) (AdoptionResult, error) {
	if journal == nil {
		return AdoptionResult{}, nil
	}
	sidecar := filepath.Join(runDir, steerSidecarPath)
	body, err := os.ReadFile(sidecar)
	if err != nil {
		if os.IsNotExist(err) {
			return AdoptionResult{}, nil
		}
		return AdoptionResult{}, err
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) == 0 {
		return AdoptionResult{}, nil
	}
	// Every row the journal already carries an adoption digest for is skipped, so the
	// pass can be retried as often as it likes.
	adopted := map[string]bool{}
	if existing, err := OpenJournalRead(journalPath); err == nil {
		for _, entry := range existing.Entries() {
			if entry.Steer != nil && entry.Steer.AdoptedDigest != "" {
				adopted[entry.Steer.AdoptedDigest] = true
			}
		}
	}
	result := AdoptionResult{}
	remaining := []string{}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		sum := sha256.Sum256([]byte(line))
		digest := hex.EncodeToString(sum[:])
		if adopted[digest] {
			continue
		}
		var entry Entry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			// A line that cannot be read is not silently dropped: it stays in the file
			// so the next pass can report it again rather than lose it.
			remaining = append(remaining, line)
			continue
		}
		if entry.Steer != nil {
			entry.Steer.AdoptedFrom = steerSidecarPath
			entry.Steer.AdoptedDigest = digest
		}
		record := entry
		if record.Outcome != "steer" {
			record.Outcome = "steer"
		}
		if err := journal.Append(record); err != nil {
			remaining = append(remaining, line)
			continue
		}
		result.Adopted++
	}
	if len(remaining) == 0 {
		if err := os.Remove(sidecar); err != nil && !os.IsNotExist(err) {
			return result, err
		}
		return result, nil
	}
	if err := os.WriteFile(sidecar, []byte(strings.Join(remaining, "\n")+"\n"), 0o600); err != nil {
		return result, err
	}
	return result, nil
}

// watchSteers adopts steers written beside the journal while the run is live, on the
// run's own clock, until ctx ends or stop is closed. It returns a function that waits
// for the watcher to finish.
func watchSteers(ctx context.Context, journal *Journal, journalPath, runDir string) func() {
	done := make(chan struct{})
	stop := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(adoptionEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-ticker.C:
				// A failed pass is retried on the next tick: the file is still there, and
				// losing an intervention is worse than a repeated read.
				_, _ = adoptSteers(journal, journalPath, runDir)
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() { close(stop) })
		<-done
	}
}
