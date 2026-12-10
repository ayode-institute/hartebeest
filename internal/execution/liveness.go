// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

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
	livenessEvery = registry.LivenessEvery
	livenessStale = registry.LivenessStale
)

// livenessRow is the newest row of <leaf>/@liveness — the instance's own statement
// about whether it is producing anything. Only the fields a refusal cites are read;
// the rest stays in the record for the reader that wants it.
type livenessRow struct {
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

// supervisionRow is the newest row of <leaf>/@supervision for the instance
// being judged. It exists because no single observer is trusted: an instance
// that says it is working while the supervisor says its process is gone is dead,
// and the supervisor is the one that can see the process. A leaf shared by a
// worker and its observers holds several instances' rows, so the instance is
// part of the selection.
type supervisionRow struct {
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

// livenessDeclaration reads the instance's own record and turns it into the
// verdict the reply reader obeys.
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
func livenessDeclaration(leaf, stateDir, toolsPath, instance string) func(context.Context) (reply.Declaration, bool) {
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
		var row livenessRow
		if err := json.Unmarshal(raw, &row); err != nil {
			return reply.Declaration{}, false
		}
		verdict := strings.TrimSpace(row.Verdict)
		evidence := fmt.Sprintf("reasoning %d chars, content %d, toolArgs %d, endedToolCalls %d, turns %d",
			row.SinceStart.ReasoningChars, row.SinceStart.ContentChars,
			row.SinceStart.ToolArgChars, row.SinceStart.EndedToolCalls, row.SinceStart.Turns)
		idle := time.Duration(row.IdleMs) * time.Millisecond
		lastProgress := row.LastProgressAt
		// A record that has stopped being written is not a quiet instance: the
		// writer runs on its own timer, so silence means the writer is gone.
		if published, ok := parseTimestamp(row.TS); ok && time.Since(published) > livenessStale {
			verdict = "dead"
			evidence = fmt.Sprintf("%s; the record has not been published for %s", evidence, time.Since(published).Round(time.Second))
		}
		// A tool call that was handed to its tool and has not ended keeps the
		// instance working: the stream is silent because the tool is running, and
		// the tool's own progress is the evidence. The liveness row cannot see it —
		// tool execution belongs to the lifecycle feed, not to the model stream —
		// so a suite that runs for twenty minutes would otherwise be called idle.
		if verdict == "stalled" {
			if tool, open := openCall(toolsPath); open {
				verdict = "working"
				evidence = fmt.Sprintf("%s; tool call %q is executing", evidence, tool)
			}
		}
		if verdict == "working" {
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

// openCall reports the newest tool call when it was handed to its tool and has
// not ended. A row that names a tool with no `end` phase and carries the input's
// size and digest means the arguments completed and the tool owns the call.
func openCall(path string) (string, bool) {
	if strings.TrimSpace(path) == "" {
		return "", false
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		line := strings.TrimSpace(lines[index])
		if line == "" {
			continue
		}
		var row struct {
			Tool       string `json:"tool"`
			Phase      string `json:"phase"`
			InputBytes int64  `json:"inputBytes"`
		}
		if json.Unmarshal([]byte(line), &row) != nil {
			continue
		}
		if row.Phase == "end" {
			return "", false
		}
		if row.Tool != "" && row.InputBytes > 0 {
			return row.Tool, true
		}
		return "", false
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
	var row supervisionRow
	if err := json.Unmarshal(raw, &row); err != nil {
		return false, ""
	}
	if row.Alive != nil && !*row.Alive {
		return true, "the supervisor reports the instance is not alive"
	}
	return false, ""
}
