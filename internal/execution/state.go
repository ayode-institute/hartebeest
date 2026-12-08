// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ayode-institute/hartebeest/internal/klipspringer"
	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/router"
)

// The issue leaf carries three append-only collections. Hartebeest owns @state:
// one row per completed or stopped route-step transition. The local
// journal.jsonl remains authoritative; @state is the fleet-visible history the
// readers follow. An append that fails is logged and skipped, and the missing
// rows are reconciled from the journal on the next status or resume.
const stateCollection = "@state"

// stateRowVersion is the only @state row version Hartebeest writes.
const stateRowVersion = 1

// fuseSuperMagic identifies a FUSE filesystem. A Sassaby registry is FUSE, and
// its [_count] helper is the atomic append; on a plain filesystem (tests, a
// temporary registry) the collection file is appended directly.
const fuseSuperMagic = 0x65735546

// warnState reports an @state failure. The journal is authoritative, so a
// registry write that cannot land is never allowed to fail the route.
var warnState = func(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "hartebeest: @state: "+format+"\n", args...)
}

// StateRow is one @state record. Field names are the cross-repository contract;
// do not rename them or reuse Oribi's liveness vocabulary (`state`, `verdict`).
type StateRow struct {
	V          int      `json:"v"`
	Seq        int64    `json:"seq"`
	TS         string   `json:"ts"`
	Issue      string   `json:"issue"`
	Run        string   `json:"run"`
	Host       string   `json:"host"`
	Step       string   `json:"step"`
	Agent      string   `json:"agent"`
	Instance   string   `json:"instance"`
	AgentRun   string   `json:"agentRun"`
	From       string   `json:"from"`
	To         string   `json:"to"`
	Outcome    string   `json:"outcome"`
	Decision   string   `json:"decision"`
	Reason     string   `json:"reason"`
	DurationMs int64    `json:"durationMs"`
	Evidence   []string `json:"evidence"`
	Terminal   bool     `json:"terminal"`
}

// stateWriter appends rows to one issue leaf.
type stateWriter struct {
	leaf  string
	issue string
	run   string
	host  string
	now   func() time.Time
}

func newStateWriter(leaf, issue, runID, host string, now func() time.Time) stateWriter {
	if now == nil {
		now = time.Now
	}
	return stateWriter{leaf: leaf, issue: issue, run: runID, host: host, now: now}
}

func hostName() string {
	host, err := os.Hostname()
	if err != nil {
		return ""
	}
	return host
}

// append writes one row unless the same run, step and outcome is already
// recorded. The sequence is the leaf's next integer; a replayed journal or a
// repeated stop therefore cannot duplicate a transition.
func (w stateWriter) append(row StateRow) error {
	if strings.TrimSpace(w.leaf) == "" || strings.TrimSpace(w.issue) == "" {
		return nil
	}
	existing, err := readStateRows(w.leaf)
	if err != nil {
		return err
	}
	for _, recorded := range existing {
		if recorded.Run == w.run && recorded.Step == row.Step && recorded.Outcome == row.Outcome {
			return nil
		}
	}
	var max int64
	for _, recorded := range existing {
		if recorded.Seq > max {
			max = recorded.Seq
		}
	}
	row.V = stateRowVersion
	row.Seq = max + 1
	row.Issue = w.issue
	row.Run = w.run
	row.Host = w.host
	if row.TS == "" {
		row.TS = w.now().UTC().Format(time.RFC3339Nano)
	}
	if row.Evidence == nil {
		row.Evidence = []string{}
	}
	if row.AgentRun == "" && row.Instance != "" {
		row.AgentRun = agentRunName(w.host, w.now(), row.Instance)
	}
	encoded, err := json.Marshal(row)
	if err != nil {
		return err
	}
	return appendStateRecord(w.leaf, encoded)
}

// appendStateRecord appends one encoded row. On a Sassaby mount the [_count]
// helper appends atomically and starts a missing collection at zero; on a plain
// filesystem the collection is opened with O_APPEND. If the helper refuses (an
// older mount, a plain filesystem), the direct append is the fallback.
func appendStateRecord(leaf string, encoded []byte) error {
	if err := os.MkdirAll(leaf, 0o700); err != nil {
		return err
	}
	path := filepath.Join(leaf, stateCollection)
	if isFUSE(leaf) {
		if err := os.WriteFile(path+"[_count]", append(encoded, '\n'), 0o600); err == nil {
			return nil
		}
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(append(encoded, '\n'))
	syncErr := file.Sync()
	closeErr := file.Close()
	return errors.Join(writeErr, syncErr, closeErr)
}

// isFUSE reports whether path sits on a FUSE filesystem.
func isFUSE(path string) bool {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return false
	}
	return int64(stat.Type) == fuseSuperMagic
}

// readStateRows reads the verified collection. A malformed line is skipped: a
// foreign writer's damaged row must not stop the reader from seeing the rest.
func readStateRows(leaf string) ([]StateRow, error) {
	file, err := os.Open(filepath.Join(leaf, stateCollection))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer file.Close()
	var rows []StateRow
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var trailer struct {
			Metadata json.RawMessage `json:"_metadata"`
		}
		if json.Unmarshal([]byte(line), &trailer) == nil && len(trailer.Metadata) > 0 {
			continue
		}
		var row StateRow
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			continue
		}
		rows = append(rows, row)
	}
	if err := scanner.Err(); err != nil {
		return rows, err
	}
	return rows, nil
}

// latestStateRow is the last row, which is the current route state/result.
func latestStateRow(leaf string) (*StateRow, error) {
	rows, err := readStateRows(leaf)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[len(rows)-1], nil
}

func agentRunName(host string, at time.Time, instance string) string {
	if instance == "" {
		return ""
	}
	return host + "/" + at.UTC().Format("20060102") + "/" + instance
}

// stateReason states the guard that fired in the compact form an operator
// reads: `feature-review.verdict=request_changes`.
func stateReason(decision router.Decision, fallback string) string {
	if decision.Guard.Evidence == "" {
		return fallback
	}
	return fmt.Sprintf("%s.%s=%s", decision.Guard.Evidence, decision.Guard.Field, decision.Value)
}

// appendCompletedState records one completed visit's transition. It is called
// only after the local journal has committed the completion (and, for a
// non-terminal state, the routing record), so @state can never claim a
// transition the journal does not hold.
func appendCompletedState(planning planningRecord, leaf, issueRef, step, agent, instance, from, to, decision, reason string, evidence []EvidenceRecord, durationMs int64, terminal bool, now func() time.Time) {
	if strings.TrimSpace(leaf) == "" {
		return
	}
	paths := evidencePaths(evidence)
	row := StateRow{
		Step: step, Agent: agent, Instance: instance,
		From: from, To: to, Outcome: "completed",
		Decision: decision, Reason: reason,
		DurationMs: durationMs, Evidence: paths, Terminal: terminal,
	}
	writer := newStateWriter(leaf, issueRef, planning.RunID, hostName(), now)
	if err := writer.append(row); err != nil {
		warnState("append completed %s: %v", step, err)
	}
}

// appendStoppedState records a stopped visit: from == to, outcome stopped, with
// the reason the harness recorded. A run that stopped before its issue was
// selected has no leaf to address, and the row is left to the reconciler.
func appendStoppedState(planning planningRecord, runDir string, where Entry, instanceDir string, now func() time.Time) {
	leaf, issueRef, found, err := recordedLeafTarget(runDir, planning)
	if err != nil {
		warnState("read leaf record: %v", err)
		return
	}
	if !found {
		return
	}
	instance, durationMs := instanceIdentity(instanceDir, now)
	writer := newStateWriter(leaf, issueRef, planning.RunID, hostName(), now)
	row := StateRow{
		Step: where.StepID, Agent: where.Agent, Instance: instance,
		From: where.State, To: where.State, Outcome: "stopped",
		Reason: where.Reason, DurationMs: durationMs,
		Evidence: evidencePaths(where.Evidence), Terminal: false,
	}
	if err := writer.append(row); err != nil {
		warnState("append stopped %s: %v", where.StepID, err)
	}
}

// instanceIdentity reads the launched instance's identity without trusting
// anything the instance says about itself: the run name comes from the ready
// file, and the duration from the prompt the harness wrote at the visit's start.
func instanceIdentity(instanceDir string, now func() time.Time) (string, int64) {
	if strings.TrimSpace(instanceDir) == "" {
		return "", 0
	}
	instance := ""
	if raw, err := os.ReadFile(filepath.Join(instanceDir, "ready.json")); err == nil {
		if ready, err := klipspringer.ParseReady(raw); err == nil {
			instance = filepath.Base(ready.RunDir)
		}
	}
	durationMs := int64(0)
	for _, name := range []string{"prompt.txt", "launch.json"} {
		if info, err := os.Stat(filepath.Join(instanceDir, name)); err == nil {
			durationMs = now().Sub(info.ModTime()).Milliseconds()
			break
		}
	}
	if durationMs < 0 {
		durationMs = 0
	}
	return instance, durationMs
}

func evidencePaths(records []EvidenceRecord) []string {
	paths := make([]string, 0, len(records))
	for _, record := range records {
		paths = append(paths, record.Artifact)
	}
	return paths
}

// stateRowsFromJournal reconstructs the @state rows the local journal implies.
// The completion entry records the state it completed; the routing record that
// follows it names the edge that fired. A terminal completion has no routing
// record, and its row names the terminal state as both ends of the transition.
func stateRowsFromJournal(entries []Entry, document *machine.Machine) []StateRow {
	var rows []StateRow
	for index, entry := range entries {
		switch entry.Outcome {
		case "completed":
			row := StateRow{
				Step: entry.StepID, Agent: entry.Agent,
				Instance: instanceFromDir(entry.InstanceRunDir),
				From:     entry.State, To: entry.State,
				Outcome: "completed", Evidence: evidencePaths(entry.Evidence),
				TS: entry.At,
			}
			if index+1 < len(entries) {
				next := entries[index+1]
				if next.Outcome == "routed" && next.FromState == entry.State {
					row.To = next.ToState
					row.Reason = next.Reason
					row.Decision = decisionFromReason(next.Reason)
				}
			}
			if document != nil && document.IsTerminal(entry.State) {
				row.To = entry.State
				row.Terminal = true
			}
			rows = append(rows, row)
		case "stopped":
			rows = append(rows, StateRow{
				Step: entry.StepID, Agent: entry.Agent,
				Instance: instanceFromDir(entry.InstanceRunDir),
				From:     entry.State, To: entry.State,
				Outcome: "stopped", Reason: entry.Reason,
				Evidence: evidencePaths(entry.Evidence), TS: entry.At,
			})
		}
	}
	return rows
}

func instanceFromDir(instanceDir string) string {
	if strings.TrimSpace(instanceDir) == "" {
		return ""
	}
	if raw, err := os.ReadFile(filepath.Join(instanceDir, "ready.json")); err == nil {
		if ready, err := klipspringer.ParseReady(raw); err == nil {
			return filepath.Base(ready.RunDir)
		}
	}
	return ""
}

// decisionFromReason recovers the decision value from a routing reason of the
// form `evidence.field equals "value"`. A reason that does not carry one keeps
// the whole text in the reason field.
func decisionFromReason(reason string) string {
	const marker = " equals "
	index := strings.LastIndex(reason, marker)
	if index < 0 {
		return ""
	}
	value := strings.TrimSpace(reason[index+len(marker):])
	value = strings.Trim(value, `"`)
	return value
}

// reconcileState appends the @state rows the journal implies but the leaf does
// not yet hold. The journal is authoritative; a reconciliation failure is
// logged and never fails status or resume.
func reconcileState(planning planningRecord, runDir string, entries []Entry, document *machine.Machine, now func() time.Time) {
	leaf, issueRef, found, err := recordedLeafTarget(runDir, planning)
	if err != nil {
		warnState("reconcile: %v", err)
		return
	}
	if !found {
		return
	}
	writer := newStateWriter(leaf, issueRef, planning.RunID, hostName(), now)
	for _, row := range stateRowsFromJournal(entries, document) {
		if err := writer.append(row); err != nil {
			warnState("reconcile %s: %v", row.Step, err)
			return
		}
	}
}
