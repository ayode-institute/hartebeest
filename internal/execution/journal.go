// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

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
	"sync"
	"syscall"
	"time"

	"github.com/ayode-institute/hartebeest/internal/lifecycle"
)

// ErrJournal classifies a journal that cannot be trusted.
var ErrJournal = errors.New("execution journal refused")

// EvidenceRecord is one artifact a completed step produced, bound by digest.
type EvidenceRecord struct {
	Name     string `json:"name"`
	Artifact string `json:"artifact"`
	SHA256   string `json:"sha256"`
	Bytes    int64  `json:"bytes"`
}

// PreflightRecord is the output-free journal view of one route-wide
// preparation verification, index refresh or terminal de-init.
type PreflightRecord struct {
	Action   string           `json:"action"`
	Script   string           `json:"script,omitempty"`
	SHA256   string           `json:"sha256,omitempty"`
	Status   int              `json:"status"`
	Flags    []string         `json:"flags,omitempty"`
	Duration int64            `json:"durationMilliseconds,omitempty"`
	Stdout   lifecycle.Output `json:"stdout,omitempty"`
	Stderr   lifecycle.Output `json:"stderr,omitempty"`
	Reason   string           `json:"reason,omitempty"`
}

// PlanCheckRecord references the authoritative, immutable result of one visit.
// Findings is a count, never the finding list; the artifact carries that list.
type PlanCheckRecord struct {
	Artifact string `json:"artifact"`
	SHA256   string `json:"sha256"`
	Findings int    `json:"findings"`
	Status   string `json:"status"`
}

// ConvergenceRecord is the structured record that a state's convergence policy
// fired on the completed review. Findings holds the repeated finding identities
// under the policy's id or fingerprint; Evidence names the artifact they came
// from. Keeping this record even when the convergence route equals the verdict's
// edge makes a non-progressing repeat visible to the journal reader and to the
// state the review entered.
type ConvergenceRecord struct {
	Evidence string   `json:"evidence"`
	Findings []string `json:"findings"`
	After    int      `json:"after"`
	Route    string   `json:"route"`
}

// Entry is one journal record: a completed step, or the stop that ended a run.
// WorktreeHeadRecord is the exact before/after commit of one accepted worktree
// HEAD transition. It appears on a completed step row when the state declares
// mayAdvanceHead, and on the preparation.refreshed row that reconciles the
// frozen preparation to that evidenced head.
type WorktreeHeadRecord struct {
	Before string `json:"before"`
	After  string `json:"after"`
}

type Entry struct {
	Version   int    `json:"version"`
	RunID     string `json:"runId"`
	StepID    string `json:"stepId,omitempty"`
	State     string `json:"state,omitempty"`
	Agent     string `json:"agent,omitempty"`
	FromState string `json:"fromState,omitempty"`
	Visit     int    `json:"visit,omitempty"`
	ToState   string `json:"toState,omitempty"`
	Outcome   string `json:"outcome"`
	Reason    string `json:"reason,omitempty"`
	// Failure classifies a stop: "work" spends the state's retry budget, and
	// "infrastructure" does not. An absent value is read as work, so a journal
	// written before this field existed is bounded as it was.
	Failure  string           `json:"failure,omitempty"`
	Evidence []EvidenceRecord `json:"evidence,omitempty"`
	// Decision is what the completed step decided, in one line, read from the
	// artifacts it produced: a verdict and its finding ids, a disposition and
	// its outcomes, or a checkpoint and the finding ids its evidence addresses.
	// The journal is the run's chronology, so the verdict belongs in it, not
	// only in a file a reader has to open by hand (#8341).
	Decision string `json:"decision,omitempty"`
	// PlanCheck is additive evidence for a visit gated by plan-check. Older
	// binaries strictly decoding the journal refuse this unknown field; older
	// journals omit it and remain readable. Findings never appear in this row.
	PlanCheck *PlanCheckRecord `json:"planCheck,omitempty"`
	// Convergence is additive evidence on a routed row when the completed
	// state's convergence policy fired. Older journals omit it; a run that never
	// converged carries no field.
	Convergence *ConvergenceRecord `json:"convergence,omitempty"`
	// Artifacts is the set a progress record observed in the step's instance
	// directory. It is set only on outcome "progress", which is a checkpoint and
	// never a completed step.
	Artifacts []Artifact `json:"artifacts,omitempty"`
	// LeaseChoices is the durable option binding for each bound lease-choice
	// span, recorded on the lease row before the step starts. Replay restores
	// these bindings and never re-rolls an already selected option.
	LeaseChoices []LeaseChoiceBinding `json:"leaseChoices,omitempty"`
	// Steer is set only on outcome "steer": one out-of-band instruction delivered
	// to a live instance, with the inbox item that carried it.
	Steer     *SteerRecord     `json:"steer,omitempty"`
	Lifecycle *LifecycleRecord `json:"lifecycle,omitempty"`
	Preflight *PreflightRecord `json:"preflight,omitempty"`
	// WorktreeHead records an observed change of the worktree HEAD across a
	// completed step or an accepted preparation refresh. It is written only
	// when the machine state declares mayAdvanceHead, so an undeclared change
	// can never become an accepted transition for a later resume.
	WorktreeHead   *WorktreeHeadRecord `json:"worktreeHead,omitempty"`
	Handoff        *Handoff            `json:"handoff,omitempty"`
	InstanceRunDir string              `json:"instanceRunDir,omitempty"`
	At             string              `json:"at"`
	Previous       string              `json:"previous,omitempty"`
	Digest         string              `json:"digest"`
}

// Journal is an append-only, hash-chained record of one route execution.
//
// It is single-writer by construction: Append computes each entry's `previous`
// from the writer's own view of the tail, so a second process appending to the
// same file would chain from a stale digest and break verification. A live run
// did exactly that — a second resume against an in-flight run wrote a stop whose
// `previous` pointed two entries back, and the journal then refused to load.
type Journal struct {
	path    string
	entries []Entry
	lock    *os.File
	// mu serialises Append against itself. A step's artifact watcher appends
	// progress records from its own goroutine while the step's main loop is
	// blocked reading the reply, so the single-writer rule needs a lock, not
	// just a convention.
	mu sync.Mutex
}

// OpenJournal reads and verifies an existing journal. A missing journal is an
// empty one; a journal whose chain does not verify is refused.
// OpenJournal opens the journal for writing and takes its exclusive lock.
func OpenJournal(path string) (*Journal, error) {
	return openJournal(path, true)
}

// OpenJournalRead opens the journal for reading only: `status` must never take
// the writer lock a live run holds.
func OpenJournalRead(path string) (*Journal, error) {
	return openJournal(path, false)
}

func openJournal(path string, write bool) (*Journal, error) {
	journal := &Journal{path: path}
	if write {
		if err := journal.acquire(); err != nil {
			return nil, err
		}
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return journal, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrJournal, err)
	}
	lines := bytes.Split(bytes.TrimSuffix(data, []byte{'\n'}), []byte{'\n'})
	if len(data) == 0 {
		lines = nil
	}
	previous := ""
	for index, line := range lines {
		var entry Entry
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&entry); err != nil {
			return nil, fmt.Errorf("%w: line %d: %v", ErrJournal, index+1, err)
		}
		if entry.Version != 1 || entry.RunID == "" || entry.Outcome == "" {
			return nil, fmt.Errorf("%w: line %d is incomplete", ErrJournal, index+1)
		}
		if entry.Previous != previous {
			return nil, fmt.Errorf("%w: line %d does not follow the chain", ErrJournal, index+1)
		}
		recomputed, err := digestOf(entry)
		if err != nil || recomputed != entry.Digest {
			return nil, fmt.Errorf("%w: line %d does not match its digest", ErrJournal, index+1)
		}
		previous = entry.Digest
		journal.entries = append(journal.entries, entry)
	}
	return journal, nil
}

func digestOf(entry Entry) (string, error) {
	entry.Digest = ""
	encoded, err := json.Marshal(entry)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

// journalWriterActive reports whether a process currently holds the journal's
// writer lock. It is a snapshot used by status to avoid racing a live run's own
// @state appends; the flock is released immediately.
func journalWriterActive(path string) bool {
	lock, err := os.OpenFile(path+".lock", os.O_RDWR, 0600)
	if err != nil {
		return false
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return true
	}
	_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	return false
}

// acquire takes the journal's exclusive writer lock. The lock is held for the
// process's lifetime; the kernel releases it if the process dies.
func (j *Journal) acquire() error {
	if err := os.MkdirAll(filepath.Dir(j.path), 0700); err != nil {
		return fmt.Errorf("%w: %v", ErrJournal, err)
	}
	lock, err := os.OpenFile(j.path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrJournal, err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		return fmt.Errorf("%w: another run holds %s; a journal has one writer", ErrJournal, j.path)
	}
	j.lock = lock
	return nil
}

// Close releases the writer lock. A journal left open keeps the run exclusively
// held, which is the point.
func (j *Journal) Close() error {
	if j.lock == nil {
		return nil
	}
	lock := j.lock
	j.lock = nil
	_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	return lock.Close()
}

// Append records one entry and fsyncs it before returning.
func (j *Journal) Append(entry Entry) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	entry.Version = 1
	if entry.At == "" {
		entry.At = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if len(j.entries) > 0 {
		entry.Previous = j.entries[len(j.entries)-1].Digest
	}
	digest, err := digestOf(entry)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrJournal, err)
	}
	entry.Digest = digest
	encoded, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrJournal, err)
	}
	file, err := os.OpenFile(j.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrJournal, err)
	}
	_, writeErr := file.Write(append(encoded, '\n'))
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return fmt.Errorf("%w: %v", ErrJournal, err)
	}
	j.entries = append(j.entries, entry)
	return nil
}

// Entries returns the verified entries in order.
func (j *Journal) Entries() []Entry {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]Entry(nil), j.entries...)
}

// Completed reports the steps whose recorded outcome is completed.
func (j *Journal) Completed() map[string]bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	completed := map[string]bool{}
	for _, entry := range j.entries {
		if entry.Outcome == "completed" && entry.StepID != "" {
			completed[entry.StepID] = true
		}
	}
	return completed
}

// Path is the journal file.
func (j *Journal) Path() string { return j.path }

// ensureDirectory makes one private directory beneath the run directory.
func ensureDirectory(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return fmt.Errorf("%w: %v", ErrJournal, err)
	}
	return nil
}

// readBounded reads one regular file with a size bound.
func readBounded(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrJournal, path)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("%w: %s is %d bytes; the limit is %d", ErrJournal, path, info.Size(), limit)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrJournal, err)
	}
	return data, nil
}

// fileDigest hashes one file without loading it whole.
func fileDigest(path string) (string, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	hash := sha256.New()
	written, err := io.Copy(hash, io.LimitReader(file, 1<<30))
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hash.Sum(nil)), written, nil
}

// resolveArtifact maps an evidence path into one of the roots the step may use.
func resolveArtifact(artifact, target string, roots ...string) (string, error) {
	candidate := artifact
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(target, candidate)
	}
	absolute, err := filepath.Abs(candidate)
	if err != nil {
		return "", fmt.Errorf("%w: evidence artifact: %v", ErrExecution, err)
	}
	absolute = filepath.Clean(absolute)
	inside := false
	for _, root := range append([]string{target}, roots...) {
		if root == "" {
			continue
		}
		if rel, err := filepath.Rel(root, absolute); err == nil && rel != ".." && !bytesHasParentPrefix(rel) {
			inside = true
			break
		}
	}
	if !inside {
		return "", fmt.Errorf("%w: evidence artifact %s is outside the target and the run directory", ErrExecution, artifact)
	}
	info, err := os.Lstat(absolute)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%w: evidence artifact %s is not a regular file", ErrExecution, artifact)
	}
	return absolute, nil
}

func bytesHasParentPrefix(relative string) bool {
	return relative == ".." || len(relative) > 3 && relative[:3] == ".."+string(filepath.Separator)
}
