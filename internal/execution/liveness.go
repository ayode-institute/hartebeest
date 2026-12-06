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

	"github.com/ayode-institute/hartebeest/internal/reply"
)

// livenessEvery is how often an instance publishes @liveness. A record older than
// three intervals has stopped being written, and an instance that has stopped
// writing it is dead rather than quiet: the writer runs on a timer of its own.
const livenessEvery = 10 * time.Second

// livenessStale is the readiness allowance: three missed publications, plus a
// margin for a slow disk.
const livenessStale = 4 * livenessEvery

// livenessRow is the newest row of <leaf>/@liveness — the instance's own statement
// about whether it is producing anything. Only the fields a refusal cites are read;
// the rest stays in the record for the reader that wants it.
type livenessRow struct {
	V              int    `json:"v"`
	TS             string `json:"ts"`
	State          string `json:"state"`
	ProgressSeq    int64  `json:"progressSeq"`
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

// supervisionRow is the newest row of <leaf>/@supervision. It exists because no
// single observer is trusted: an instance that says it is working while the
// supervisor says its process is gone is dead, and the supervisor is the one that
// can see the process.
type supervisionRow struct {
	Alive *bool  `json:"alive"`
	TS    string `json:"ts"`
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
func livenessDeclaration(leaf string) func(context.Context) (reply.Declaration, bool) {
	if strings.TrimSpace(leaf) == "" {
		return nil
	}
	declaration := func(context.Context) (reply.Declaration, bool) {
		raw, found, err := newestJSONRow(filepath.Join(leaf, "@liveness"))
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
		if verdict == "working" {
			if dead, why := supervisedDead(leaf); dead {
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

// supervisedDead reports a supervisor that says the instance is not running. An
// absent or unreadable record is not evidence of death: silence never kills a step.
func supervisedDead(leaf string) (bool, string) {
	raw, found, err := newestJSONRow(filepath.Join(leaf, "@supervision"))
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
