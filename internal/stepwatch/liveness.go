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
	V              int    `json:"v"`
	TS             string `json:"ts"`
	State          string `json:"state"`
	ProgressSeq    uint64 `json:"progressSeq"`
	LastProgressAt string `json:"lastProgressAt"`
	IdleMs         int64  `json:"idleMs"`
	Verdict        string `json:"verdict"`
	SinceStart     struct {
		ReasoningChars int64 `json:"reasoningChars"`
		ContentChars   int64 `json:"contentChars"`
		ToolArgChars   int64 `json:"toolArgChars"`
		EndedToolCalls int64 `json:"endedToolCalls"`
		Turns          int64 `json:"turns"`
	} `json:"sinceStart"`
}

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
		// A tool call that was handed to its tool and has not ended keeps the
		// instance working: the stream is silent because the tool is running, and
		// the tool's own progress is the evidence. The liveness row cannot see it —
		// tool execution belongs to the lifecycle feed, not to the model stream —
		// so a suite that runs for twenty minutes would otherwise be called idle.
		if verdict == "stalled" {
			if tool, open := OpenCall(toolsPath, instance); open {
				verdict = "working"
				evidence = fmt.Sprintf("%s; tool call %q is executing", evidence, tool)
			}
		}
		if verdict == "working" || verdict == "paused" {
			if dead, why := supervisedDead(supervisionPath, instance); dead {
				verdict = "dead"
				evidence = fmt.Sprintf("%s; %s", evidence, why)
			}
		}
		if verdict == "" {
			return reply.Declaration{}, false
		}
		return reply.Declaration{
			Verdict: verdict, Idle: idle, LastProgressAt: lastProgress, Evidence: evidence,
		}, true
	}
	return declaration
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
// has not seen end. The feed is shared by every instance in the run, so the
// newest row as a whole is not evidence about this one: calls are matched by id,
// and an `end` closes only the call it names.
func OpenCall(path, instance string) (string, bool) {
	if strings.TrimSpace(path) == "" {
		return "", false
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	ended := map[string]bool{}
	for index := len(lines) - 1; index >= 0; index-- {
		line := strings.TrimSpace(lines[index])
		if line == "" {
			continue
		}
		var row struct {
			Instance string `json:"instance"`
			Tool     string `json:"tool"`
			CallID   string `json:"callId"`
			Phase    string `json:"phase"`
		}
		if json.Unmarshal([]byte(line), &row) != nil {
			continue
		}
		if instance != "" && row.Instance != "" && row.Instance != instance {
			continue
		}
		switch row.Phase {
		case "end":
			if row.CallID != "" {
				ended[row.CallID] = true
			}
		case "start":
			if row.CallID != "" && ended[row.CallID] {
				continue
			}
			if row.Tool != "" {
				return row.Tool, true
			}
		}
	}
	return "", false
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
