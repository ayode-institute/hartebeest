// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package stepwatch

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ayode-institute/hartebeest/internal/registry"
	"github.com/ayode-institute/hartebeest/internal/reply"
)

// The cadence and the readiness allowance are DECLARED in the consumer contract, not
// here: the writer and the reader both need them, and a reader that keeps its own copy
// of a publishing interval is a reader that will disagree with the writer eventually.
const (
	// Every is how often a writer publishes liveness.
	Every = registry.LivenessEvery
	// StaleAfter is when a reader may stop treating a row as fresh.
	StaleAfter = registry.LivenessStale
)

// Row is the newest row of <leaf>/@liveness — the instance's own statement
// about whether it is producing anything. Only the fields a refusal cites are read;
// the rest stays in the record for the reader that wants it.
type Row struct {
	V                  int    `json:"v"`
	TS                 string `json:"ts"`
	State              string `json:"state"`
	ProgressSeq        uint64 `json:"progressSeq"`
	LastProgressAt     string `json:"lastProgressAt"`
	LastProgressKind   string `json:"lastProgressKind,omitempty"`
	LastProgressDetail string `json:"lastProgressDetail,omitempty"`
	LastActivityAt     string `json:"lastActivityAt,omitempty"`
	OpenTool           string `json:"openTool,omitempty"`
	OpenToolStartedAt  string `json:"openToolStartedAt,omitempty"`
	IdleMs             int64  `json:"idleMs"`
	Verdict            string `json:"verdict"`
	SinceStart         struct {
		ReasoningChars int64 `json:"reasoningChars"`
		ContentChars   int64 `json:"contentChars"`
		ToolArgChars   int64 `json:"toolArgChars"`
		EndedToolCalls int64 `json:"endedToolCalls"`
		Turns          int64 `json:"turns"`
	} `json:"sinceStart"`
}

// progressRow is Hartebeest's canonical semantic progress snapshot at
// <stateDir>/progress.json. It records actual progress (changed artifacts,
// completed tool calls, completed turns, transitions) and the next timeout
// deadline; heartbeats and tool starts never advance it.
type progressRow struct {
	V                  int    `json:"v"`
	TS                 string `json:"ts"`
	Issue              string `json:"issue,omitempty"`
	Run                string `json:"run,omitempty"`
	Host               string `json:"host,omitempty"`
	Step               string `json:"step,omitempty"`
	State              string `json:"state,omitempty"`
	Instance           string `json:"instance,omitempty"`
	Agent              string `json:"agent,omitempty"`
	ProgressSeq        uint64 `json:"progressSeq"`
	LastProgressAt     string `json:"lastProgressAt"`
	LastProgressKind   string `json:"lastProgressKind,omitempty"`
	LastProgressDetail string `json:"lastProgressDetail,omitempty"`
	LastActivityAt     string `json:"lastActivityAt,omitempty"`
	OpenTool           string `json:"openTool,omitempty"`
	OpenToolStartedAt  string `json:"openToolStartedAt,omitempty"`
	OpenToolAgeMs      int64  `json:"openToolAgeMs,omitempty"`
	IdleTimeoutMs      int64  `json:"idleTimeoutMs,omitempty"`
	ToolTimeoutMs      int64  `json:"toolTimeoutMs,omitempty"`
	TimeoutAt          string `json:"timeoutAt,omitempty"`
	TimeoutReason      string `json:"timeoutReason,omitempty"`
	MaxDurationAt      string `json:"maxDurationAt,omitempty"`
}

// watchdogRow is Eland's structured stop instruction beside the progress file.
// It carries the reason Hartebeest must record instead of a generic failure.
type watchdogRow struct {
	V        int    `json:"v"`
	TS       string `json:"ts"`
	Instance string `json:"instance,omitempty"`
	Step     string `json:"step,omitempty"`
	Reason   string `json:"reason"`
	Detail   string `json:"detail,omitempty"`
}

// DefaultToolTimeout bounds one open tool call when neither the state machine
// nor the progress record supplies an explicit budget.
const DefaultToolTimeout = time.Hour

// SupervisionRow is the newest row of <leaf>/@supervision for the instance
// being judged. It exists because no single observer is trusted: an instance
// that says it is working while the supervisor says its process is gone is dead,
// and the supervisor is the one that can see the process. A leaf shared by a
// worker and its observers holds several instances' rows, so the instance is
// part of the selection.
type SupervisionRow struct {
	Alive    *bool  `json:"alive"`
	TS       string `json:"ts"`
	Instance string `json:"instance"`
}

// newestJSONRow returns the last non-empty line of a collection file.
func newestJSONRow(path string) ([]byte, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		line := strings.TrimSpace(lines[index])
		if line == "" {
			continue
		}
		return []byte(line), true, nil
	}
	return nil, false, nil
}

// newestInstanceRow returns the newest row of a shared collection that belongs
// to one instance. A leaf holds every instance that served the issue, and a
// worker and its observer write to the same collection; the last line as a whole
// is not evidence about either of them.
func newestInstanceRow(path, instance string) ([]byte, bool, error) {
	if instance == "" {
		return newestJSONRow(path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		line := strings.TrimSpace(lines[index])
		if line == "" {
			continue
		}
		var probe struct {
			Instance string `json:"instance"`
		}
		if json.Unmarshal([]byte(line), &probe) != nil {
			continue
		}
		if probe.Instance == instance {
			return []byte(line), true, nil
		}
	}
	return nil, false, nil
}

func parseTimestamp(raw string) (time.Time, bool) {
	if strings.TrimSpace(raw) == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

// Declaration reads the instance's own record and turns it into the verdict
// the reply reader obeys.
//
// When the record exists it is authoritative: a working agent is never cut by a
// window measured from a message snapshot that cannot see it, which is how a
// twenty-minute tool-argument write was killed. The snapshot and the gateway frame
// journal remain only as the fallback for an instance that publishes no record.
//
// The record lives beside the run's state in storage v2 and beside the leaf in
// the legacy layout: the leaf keeps the records, the state keeps the live
// snapshot. Reading the leaf alone in a v2 run finds nothing, and an instance
// that died would wait for the idle window instead of being seen.
func Declaration(leaf, stateDir, toolsPath, instance string) func(context.Context) (reply.Declaration, bool) {
	livePath, supervisionPath := "", ""
	switch {
	case strings.TrimSpace(stateDir) != "":
		livePath = filepath.Join(stateDir, "liveness.json")
		supervisionPath = filepath.Join(stateDir, "supervision.json")
	case strings.TrimSpace(leaf) != "":
		livePath = filepath.Join(leaf, "@liveness")
		supervisionPath = filepath.Join(leaf, "@supervision")
	default:
		return nil
	}
	declaration := func(context.Context) (reply.Declaration, bool) {
		raw, found, err := newestInstanceRow(livePath, instance)
		if err != nil || !found {
			if progress, ok := readFreshProgress(stateDir, instance); ok {
				return declarationFromProgress(progress, Row{}, stateDir, toolsPath, instance, ""), true
			}
			return reply.Declaration{}, false
		}
		var row Row
		if err := json.Unmarshal(raw, &row); err != nil {
			return reply.Declaration{}, false
		}
		verdict := strings.TrimSpace(row.Verdict)
		evidence := fmt.Sprintf("reasoning %d chars, content %d, toolArgs %d, endedToolCalls %d, turns %d",
			row.SinceStart.ReasoningChars, row.SinceStart.ContentChars,
			row.SinceStart.ToolArgChars, row.SinceStart.EndedToolCalls, row.SinceStart.Turns)
		idle := time.Duration(row.IdleMs) * time.Millisecond
		lastProgress := row.LastProgressAt
		// A stale record means the writer is delayed, not that the agent is
		// dead. Only a verdict of "dead" is the writer's own evidence of process
		// death; otherwise the supervisor supplies the process fact and a live
		// or silent supervisor leaves the decision to the reply/activity window.
		if published, ok := parseTimestamp(row.TS); ok && time.Since(published) > StaleAfter && verdict != "dead" {
			if dead, why := supervisedDead(supervisionPath, instance); dead {
				verdict = "dead"
				evidence = fmt.Sprintf("%s; the record has not been published for %s; %s",
					evidence, time.Since(published).Round(time.Second), why)
			} else {
				return reply.Declaration{}, false
			}
		}
		progress, progressOK := readFreshProgress(stateDir, instance)
		var result reply.Declaration
		if progressOK {
			result = declarationFromProgress(progress, row, stateDir, toolsPath, instance, verdict)
			// A fresh semantic progress record owns the timeout decision: a
			// stream-silence "stalled" verdict must not override live semantic
			// progress, and the reply reader applies idle/tool budgets itself.
			if verdict == "working" || verdict == "stalled" {
				result.Verdict = "working"
			}
			result.Idle = idle
			result.Evidence = evidence + " — " + result.Evidence
		} else {
			result = reply.Declaration{Verdict: verdict, Idle: idle, LastProgressAt: lastProgress, Evidence: evidence}
			if at, ok := parseTimestamp(lastProgress); ok {
				result.ProgressKnown = true
				result.ProgressAt = at
				result.ProgressSeq = row.ProgressSeq
				result.LastProgressKind = row.LastProgressKind
				result.LastProgressDetail = row.LastProgressDetail
			}
			toolTimeout := DefaultToolTimeout
			if row.OpenTool != "" {
				result.OpenTool = row.OpenTool
				if started, ok := parseTimestamp(row.OpenToolStartedAt); ok {
					result.OpenToolStartedAt = started
				}
			} else if tool, _, started, open := OpenCallDetails(toolsPath, instance, time.Now()); open {
				result.OpenTool = tool
				result.OpenToolStartedAt = started
			}
			if !result.OpenToolStartedAt.IsZero() {
				if deadline := time.Now().Sub(result.OpenToolStartedAt); deadline <= toolTimeout && verdict == "stalled" {
					result.Verdict = "working"
					result.Evidence = fmt.Sprintf("%s; tool call %q is executing", evidence, result.OpenTool)
				}
				if result.ProgressKnown && result.ProgressAt.Before(result.OpenToolStartedAt) {
					result.ProgressAt = result.OpenToolStartedAt
				}
			}
			result.ToolTimeout = toolTimeout
		}
		if reason, detail := readWatchdog(stateDir, instance); reason != "" {
			result.WatchdogReason, result.WatchdogDetail = reason, detail
		}
		if verdict == "dead" {
			result.Verdict = "dead"
		}
		if verdict == "paused" {
			result.Verdict = "paused"
		}
		if result.Verdict == "working" || result.Verdict == "paused" {
			if dead, why := supervisedDead(supervisionPath, instance); dead {
				result.Verdict = "dead"
				result.Evidence = fmt.Sprintf("%s; %s", result.Evidence, why)
			}
		}
		if result.Verdict == "" {
			return reply.Declaration{}, false
		}
		return result, true
	}
	return declaration
}

func declarationFromProgress(progress progressRow, row Row, stateDir, toolsPath, instance, verdict string) reply.Declaration {
	result := reply.Declaration{
		Verdict: verdict, LastProgressAt: progress.LastProgressAt,
		ProgressSeq: progress.ProgressSeq, LastProgressKind: progress.LastProgressKind,
		LastProgressDetail: progress.LastProgressDetail,
		Evidence: fmt.Sprintf("semantic progressSeq %d kind %s detail %q openTool %q idleTimeout %s toolTimeout %s maxDurationAt %s",
			progress.ProgressSeq, progress.LastProgressKind, progress.LastProgressDetail, progress.OpenTool,
			(time.Duration(progress.IdleTimeoutMs) * time.Millisecond).Round(time.Second),
			(time.Duration(progress.ToolTimeoutMs) * time.Millisecond).Round(time.Second), progress.MaxDurationAt),
	}
	if result.Verdict == "" {
		result.Verdict = "working"
	}
	if at, ok := parseTimestamp(progress.LastProgressAt); ok {
		result.ProgressKnown = true
		result.ProgressAt = at
	}
	if progress.OpenTool != "" {
		result.OpenTool = progress.OpenTool
		if started, ok := parseTimestamp(progress.OpenToolStartedAt); ok {
			result.OpenToolStartedAt = started
		}
	}
	result.ToolTimeout = time.Duration(progress.ToolTimeoutMs) * time.Millisecond
	if result.ToolTimeout <= 0 {
		result.ToolTimeout = DefaultToolTimeout
	}
	return result
}

func readFreshProgress(stateDir, instance string) (progressRow, bool) {
	if strings.TrimSpace(stateDir) == "" {
		return progressRow{}, false
	}
	var row progressRow
	if !readJSONFile(filepath.Join(stateDir, "progress.json"), &row) {
		return progressRow{}, false
	}
	if row.Instance != "" && instance != "" && row.Instance != instance {
		return progressRow{}, false
	}
	published, ok := parseTimestamp(row.TS)
	if !ok || time.Since(published) > StaleAfter {
		return progressRow{}, false
	}
	return row, true
}

func readWatchdog(stateDir, instance string) (string, string) {
	if strings.TrimSpace(stateDir) == "" {
		return "", ""
	}
	var row watchdogRow
	if !readJSONFile(filepath.Join(stateDir, "watchdog.json"), &row) {
		return "", ""
	}
	if row.Instance != "" && instance != "" && row.Instance != instance {
		return "", ""
	}
	return strings.TrimSpace(row.Reason), row.Detail
}

func readJSONFile(path string, target any) bool {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 || len(raw) > 1<<20 {
		return false
	}
	return json.Unmarshal(raw, target) == nil
}

// ToolTelemetryPath is where the run's tool lifecycle feed is written. The
// launcher publishes it under the run's telemetry directory; an older layout
// wrote it beside the journal. A reader that guesses the wrong path does not
// fail — it silently loses the only evidence that a tool is executing, and a
// twenty-minute suite reads as an idle instance.
func ToolTelemetryPath(logDir string) string {
	if strings.TrimSpace(logDir) == "" {
		return ""
	}
	written := filepath.Join(logDir, "telemetry", "tools.jsonl")
	if _, err := os.Stat(written); err == nil {
		return written
	}
	return filepath.Join(logDir, "tools.jsonl")
}

// OpenCall reports the newest tool call this instance handed to its tool and
// has not seen end.
func OpenCall(path, instance string) (string, bool) {
	tool, _, _, open := OpenCallDetails(path, instance, time.Now())
	return tool, open
}

// OpenCallDetails is OpenCall with the call's phase and start instant, which the
// semantic timeout needs to bound an executing tool. The feed is shared by every
// instance in the run: calls are matched by id and filtered by instance.
func OpenCallDetails(path, instance string, now time.Time) (tool, phase string, started time.Time, open bool) {
	if strings.TrimSpace(path) == "" {
		return "", "", time.Time{}, false
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return "", "", time.Time{}, false
	}
	type callState struct {
		tool    string
		phase   string
		started time.Time
		ended   bool
	}
	calls := map[string]*callState{}
	order := []string{}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var row struct {
			Instance string `json:"instance"`
			Tool     string `json:"tool"`
			CallID   string `json:"callId"`
			Phase    string `json:"phase"`
			TS       string `json:"ts"`
		}
		if json.Unmarshal([]byte(line), &row) != nil || strings.TrimSpace(row.CallID) == "" {
			continue
		}
		if instance != "" && row.Instance != "" && row.Instance != instance {
			continue
		}
		at, _ := parseTimestamp(row.TS)
		switch row.Phase {
		case "end":
			if state := calls[row.CallID]; state != nil {
				state.ended = true
			} else {
				calls[row.CallID] = &callState{ended: true}
			}
		case "start", "input":
			state := calls[row.CallID]
			if state == nil {
				state = &callState{}
				calls[row.CallID] = state
				order = append(order, row.CallID)
			}
			if state.ended {
				continue
			}
			if row.Tool != "" {
				state.tool = row.Tool
			}
			if row.Phase == "input" || state.phase == "" {
				state.phase = row.Phase
			}
			if state.started.IsZero() && !at.IsZero() {
				state.started = at
			}
		}
	}
	// The newest open call wins: the model may have issued parallel calls, and a
	// stuck call is identified by the newest start still lacking its end.
	for index := len(order) - 1; index >= 0; index-- {
		state := calls[order[index]]
		if state == nil || state.ended || state.tool == "" {
			continue
		}
		if state.started.IsZero() {
			state.started = now
		}
		return state.tool, state.phase, state.started, true
	}
	return "", "", time.Time{}, false
}

// supervisedDead reports a supervisor that says the instance is not running. An
// absent or unreadable record is not evidence of death: silence never kills a step.
func supervisedDead(path, instance string) (bool, string) {
	raw, found, err := newestInstanceRow(path, instance)
	if err != nil || !found {
		return false, ""
	}
	var row SupervisionRow
	if err := json.Unmarshal(raw, &row); err != nil {
		return false, ""
	}
	if row.Alive != nil && !*row.Alive {
		return true, "the supervisor reports the instance is not alive"
	}
	return false, ""
}
