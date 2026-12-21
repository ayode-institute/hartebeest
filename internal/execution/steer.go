// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// SteerRecord is the durable trace of one out-of-band instruction. Without it an
// operator's steer is an unverifiable referent: invisible to the next
// investigation, and indistinguishable from a claim about what an agent was told.
type SteerRecord struct {
	SessionID   string `json:"sessionID,omitempty"`
	InboxID     string `json:"inboxID,omitempty"`
	Interrupted bool   `json:"interrupted,omitempty"`
	TextDigest  string `json:"textDigest,omitempty"`
	// Text is the instruction, capped and marked as an excerpt when it was cut.
	// It is what a later reader needs to know what the agent was told.
	Text    string `json:"text,omitempty"`
	Excerpt bool   `json:"excerpt,omitempty"`
	// Nudge marks a steer the harness issued itself because the step stopped
	// checkpointing, as distinct from one an operator sent.
	Nudge bool `json:"nudge,omitempty"`
	// Hook names the state-transition hook that issued the instruction, so a steer
	// from the reply validator is distinguishable from an operator's and from a nudge.
	Hook string `json:"hook,omitempty"`
	// Delivered is false for an instruction the instance never received. A refusal
	// nobody got is indistinguishable from one never sent unless the record says so.
	Delivered bool `json:"delivered,omitempty"`
	// Reason carries what the hook was responding to, or why delivery failed.
	Reason string `json:"reason,omitempty"`
	// AdoptedFrom names the file this row was recorded in when the sender could not
	// reach the journal, so a reader can see the row was recorded out of band.
	AdoptedFrom string `json:"adoptedFrom,omitempty"`
	// AdoptedDigest is the sha256 of that entry, so the adopted row can be proved
	// against the file it came from and a repeated adoption can be recognised.
	AdoptedDigest string `json:"adoptedDigest,omitempty"`
}

// SteerOptions is one steer invocation.
type SteerOptions struct {
	RunDir       string
	ReadyFile    string
	StepID       string
	Text         string
	Interrupt    bool
	Klipspringer string
}

// SteerResult is what the command reports.
type SteerResult struct {
	StepID      string
	Instance    string
	SessionID   string
	InboxID     string
	Interrupted bool
	// Recorded names the file the intervention was written to: the run's journal when
	// it is stopped, and a sidecar beside it when the run is live and holds the lock.
	Recorded string
}

// instance is one running step instance, as its ready file describes it.
type instance struct {
	StepID    string
	State     string
	ReadyFile string
	SessionID string
	PID       int
	Started   time.Time
}

// steerSidecar records a steer the run's own journal could not: the running process
// holds the writer lock, so a live steer has to be recorded beside it.
const steerSidecar = "steers.jsonl"

// steerExcerpt bounds the text kept in the journal. The digest is the identity;
// the text is the explanation, and a capped explanation is still one.
const steerExcerpt = 4096

// Steer delivers an instruction into the live instance of a stopped-or-running
// run. It is the only lever that does not begin by discarding the step's work:
// stopping and retrying throws away everything the attempt has produced.
func Steer(ctx context.Context, options SteerOptions) (*SteerResult, error) {
	directory, live, planning, err := steerTarget(options)
	if err != nil {
		return nil, err
	}
	return deliverSteer(ctx, options, directory, live, planning, true)
}

// SteerReadyFile delivers an instruction to the instance named by a ready file,
// which may be a route step (<run>/steps/<step>/ready.json) or a plan's launch
// (<run>/ready.json). The run is recovered from the path by the caller, so Eland
// never has to know it. When the run already has a planning receipt the delivery
// is recorded; a plan still being authored has no receipt yet, and its caller's
// own record is the trace.
func SteerReadyFile(ctx context.Context, options SteerOptions) (*SteerResult, error) {
	if strings.TrimSpace(options.Text) == "" {
		return nil, fmt.Errorf("%w: steer needs text", ErrExecution)
	}
	if strings.TrimSpace(options.ReadyFile) == "" {
		return nil, fmt.Errorf("%w: steer needs a ready file", ErrExecution)
	}
	if !filepath.IsAbs(options.ReadyFile) || filepath.Clean(options.ReadyFile) != options.ReadyFile {
		return nil, fmt.Errorf("%w: ready file %q must be a clean absolute path", ErrExecution, options.ReadyFile)
	}
	live, err := readyInstance(options.ReadyFile, options.StepID)
	if err != nil {
		return nil, err
	}
	directory, err := filepath.Abs(options.RunDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	// A live plan has no planning receipt yet: it is written when the plan ends,
	// which is exactly the interval in which the steer is needed. Delivery is
	// still valid; only the journal record is absent. A receipt that exists but
	// cannot be read is a real fault, not an absent one.
	var planning planningRecord
	record := false
	if _, statErr := os.Stat(filepath.Join(directory, "planning.json")); statErr == nil {
		loaded, err := loadPlanning(directory)
		if err != nil {
			return nil, err
		}
		planning, record = loaded, true
	} else if !os.IsNotExist(statErr) {
		return nil, fmt.Errorf("%w: planning receipt: %v", ErrExecution, statErr)
	}
	return deliverSteer(ctx, options, directory, live, planning, record)
}

func steerTarget(options SteerOptions) (string, instance, planningRecord, error) {
	if strings.TrimSpace(options.Text) == "" {
		return "", instance{}, planningRecord{}, fmt.Errorf("%w: steer needs text", ErrExecution)
	}
	directory, err := filepath.Abs(options.RunDir)
	if err != nil {
		return "", instance{}, planningRecord{}, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	planning, err := loadPlanning(directory)
	if err != nil {
		return "", instance{}, planningRecord{}, err
	}
	live, err := liveInstance(directory)
	if err != nil {
		return "", instance{}, planningRecord{}, err
	}
	return directory, live, planning, nil
}

// readyInstance reads one ready file and names the instance it records. A ready
// file at the run root belongs to the planner's conventional planning step.
func readyInstance(path, stepID string) (instance, error) {
	body, err := readBounded(path, 64<<10)
	if err != nil {
		return instance{}, fmt.Errorf("%w: ready file: %v", ErrExecution, err)
	}
	var ready struct {
		URL       string `json:"url"`
		SessionID string `json:"sessionID"`
		PID       int    `json:"pid"`
	}
	if err := json.Unmarshal(body, &ready); err != nil || ready.URL == "" || ready.SessionID == "" || ready.PID <= 0 {
		return instance{}, fmt.Errorf("%w: ready file %q has no url, sessionID and pid", ErrExecution, path)
	}
	if strings.TrimSpace(stepID) == "" {
		dir := filepath.Dir(path)
		if filepath.Base(filepath.Dir(dir)) == "steps" {
			stepID = filepath.Base(dir)
		} else {
			stepID = "planning-1"
		}
	}
	state := stepID
	if index := strings.LastIndex(stepID, "-"); index > 0 {
		state = stepID[:index]
	}
	started := time.Time{}
	if info, err := os.Stat(path); err == nil {
		started = info.ModTime()
	}
	return instance{StepID: stepID, State: state, ReadyFile: path, SessionID: ready.SessionID, PID: ready.PID, Started: started}, nil
}

func deliverSteer(ctx context.Context, options SteerOptions, directory string, live instance, planning planningRecord, record bool) (*SteerResult, error) {
	binary := defaultName(options.Klipspringer, "klipspringer")
	arguments := []string{"steer", "--ready-file", live.ReadyFile, "--text", options.Text}
	if options.Interrupt {
		arguments = append(arguments, "--interrupt")
	}
	command := exec.CommandContext(ctx, binary, arguments...)
	var out, errOut bytes.Buffer
	command.Stdout = &out
	command.Stderr = &errOut
	if err := command.Run(); err != nil {
		detail := strings.TrimSpace(errOut.String())
		if detail == "" {
			detail = err.Error()
		}
		return nil, fmt.Errorf("%w: klipspringer steer refused: %s", ErrExecution, detail)
	}
	var response struct {
		SessionID   string `json:"sessionID"`
		InboxID     string `json:"inboxID"`
		Interrupted bool   `json:"interrupted"`
		Item        struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		} `json:"item"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &response); err != nil {
		return nil, fmt.Errorf("%w: klipspringer steer answered with %q", ErrExecution, strings.TrimSpace(out.String()))
	}
	inboxID := response.InboxID
	if inboxID == "" {
		inboxID = response.Item.Data.ID
	}
	if inboxID == "" {
		return nil, fmt.Errorf("%w: klipspringer steer did not name the inbox item", ErrExecution)
	}
	result := &SteerResult{
		StepID: live.StepID, Instance: filepath.Base(filepath.Dir(live.ReadyFile)),
		SessionID: live.SessionID, InboxID: inboxID, Interrupted: response.Interrupted,
	}
	if !record {
		return result, nil
	}
	text, excerpt := capText(options.Text, steerExcerpt)
	sum := sha256.Sum256([]byte(options.Text))
	steerRecord := SteerRecord{
		SessionID: live.SessionID, InboxID: inboxID, Interrupted: response.Interrupted,
		TextDigest: hex.EncodeToString(sum[:]), Text: text, Excerpt: excerpt,
	}
	entry := Entry{
		RunID: planning.RunID, StepID: live.StepID, State: live.State, Agent: "",
		Outcome: "steer", Steer: &steerRecord,
		At: time.Now().UTC().Format(time.RFC3339Nano),
	}
	result.Recorded = filepath.Join(directory, "journal.jsonl")
	journal, err := OpenJournal(filepath.Join(directory, "journal.jsonl"))
	if err == nil {
		defer journal.Close()
		if err := journal.Append(entry); err != nil {
			return nil, err
		}
		return result, nil
	}
	// The run owns its journal WHILE IT IS LIVE — which is exactly when a steer is
	// useful — so requiring the writer lock made the only lever for correcting a
	// running step unusable on a running step. The instruction has already been
	// delivered; the record goes to a sidecar beside the journal, and the result says
	// where, so a delivery is never failed for the sake of its own bookkeeping.
	sidecar := filepath.Join(directory, steerSidecar)
	file, ferr := os.OpenFile(sidecar, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if ferr != nil {
		return nil, fmt.Errorf("%w: the steer was delivered as inbox item %s, but neither the journal nor %s could record it: %v",
			ErrExecution, inboxID, sidecar, ferr)
	}
	defer file.Close()
	encoded, merr := json.Marshal(entry)
	if merr != nil {
		return nil, fmt.Errorf("%w: %v", ErrExecution, merr)
	}
	if _, werr := file.Write(append(encoded, '\n')); werr != nil {
		return nil, fmt.Errorf("%w: the steer was delivered as inbox item %s, but %s could not record it: %v",
			ErrExecution, inboxID, sidecar, werr)
	}
	result.Recorded = sidecar
	return result, nil
}

func capText(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	return text[:limit] + "…", true
}

// liveInstance finds the step instance that is still running: a ready file whose
// process exists. A stopped instance leaves its ready file behind, so existence
// alone is not liveness.
func liveInstance(runDir string) (instance, error) {
	paths, err := filepath.Glob(filepath.Join(runDir, "steps", "*", "ready.json"))
	if err != nil {
		return instance{}, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	sort.Strings(paths)
	candidates := make([]instance, 0, len(paths))
	for _, path := range paths {
		body, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var ready struct {
			URL       string `json:"url"`
			SessionID string `json:"sessionID"`
			PID       int    `json:"pid"`
		}
		if json.Unmarshal(body, &ready) != nil || ready.PID <= 0 || ready.SessionID == "" || ready.URL == "" {
			continue
		}
		if _, err := os.Stat(fmt.Sprintf("/proc/%d", ready.PID)); err != nil {
			continue
		}
		started := time.Time{}
		if info, err := os.Stat(path); err == nil {
			started = info.ModTime()
		}
		stepID := filepath.Base(filepath.Dir(path))
		state := stepID
		if index := strings.LastIndex(stepID, "-"); index > 0 {
			state = stepID[:index]
		}
		candidates = append(candidates, instance{
			StepID: stepID, State: state, ReadyFile: path,
			SessionID: ready.SessionID, PID: ready.PID, Started: started,
		})
	}
	if len(candidates) == 0 {
		return instance{}, fmt.Errorf("%w: this run has no live step instance to steer", ErrExecution)
	}
	newest := candidates[0]
	for _, candidate := range candidates[1:] {
		if candidate.Started.After(newest.Started) {
			newest = candidate
		}
	}
	return newest, nil
}

// steeredSince reports whether a steer was issued for this step at or after the
// instance started. It reads the journal rather than the in-memory entries
// because a steer is issued by another process, which appended to the file while
// this one was blocked reading the reply.
func steeredSince(path, stepID string, since time.Time) bool {
	journal, err := OpenJournalRead(path)
	if err != nil {
		return false
	}
	for _, entry := range journal.Entries() {
		if entry.Outcome != "steer" || entry.StepID != stepID || entry.Steer == nil {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, entry.At)
		if err != nil || at.Before(since) {
			continue
		}
		return true
	}
	return false
}
