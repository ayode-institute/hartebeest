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
	"sync"
	"time"

	"github.com/ayode-institute/hartebeest/internal/stepwatch"
)

// progressEvery is the cadence at which the semantic progress snapshot is
// refreshed even when no event occurred. It is a variable so tests can make it
// short.
var progressEvery = 2 * time.Second

// ProgressRecord is the cross-repository semantic progress contract at
// <stateDir>/progress.json. It carries real progress only: artifact changes,
// completed tool calls, completed turns and transitions. Heartbeats, liveness
// rows and tool starts never advance ProgressSeq or LastProgressAt.
type ProgressRecord struct {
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

type progressToolCall struct {
	Tool    string
	Started time.Time
}

type progressLiveness struct {
	TS             string `json:"ts"`
	Instance       string `json:"instance"`
	LastActivityAt string `json:"lastActivityAt"`
	SinceStart     struct {
		Turns          int64  `json:"turns"`
		EndedToolCalls *int64 `json:"endedToolCalls"`
	} `json:"sinceStart"`
}

type progressTracker struct {
	mu            sync.Mutex
	record        ProgressRecord
	stateDir      string
	toolsPath     string
	instance      string
	idleTimeout   time.Duration
	toolTimeout   time.Duration
	maxDurationAt time.Time
	now           func() time.Time

	toolOffset  int64
	toolPartial string
	toolOpen    map[string]progressToolCall
	toolFeed    bool

	lastTurns int64
	lastEnded int64

	watchdogReason string
	watchdogDetail string

	stop chan struct{}
	done chan struct{}
}

// startProgressTracker writes the initial progress record and starts the
// refresh loop. stateDir is the issue state directory; an empty stateDir leaves
// tracking in memory only (tests without storage).
func startProgressTracker(parent context.Context, planning planningRecord, entry Entry, instance, agent, toolsPath, stateDir string, idleTimeout, toolTimeout time.Duration, maxDurationAt time.Time, now func() time.Time) (*progressTracker, func()) {
	if now == nil {
		now = time.Now
	}
	if idleTimeout <= 0 {
		idleTimeout = 20 * time.Minute
	}
	if toolTimeout <= 0 {
		toolTimeout = stepwatch.DefaultToolTimeout
	}
	started := now()
	tracker := &progressTracker{
		stateDir: stateDir, toolsPath: toolsPath, instance: instance,
		idleTimeout: idleTimeout, toolTimeout: toolTimeout,
		maxDurationAt: maxDurationAt, now: now,
		toolOpen: map[string]progressToolCall{},
		record: ProgressRecord{
			V: 1, Issue: planning.IssueRef, Run: planning.RunID, Host: hostName(),
			Step: entry.StepID, State: entry.State, Agent: agent, Instance: instance,
			LastProgressAt: started.UTC().Format(time.RFC3339Nano),
		},
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	tracker.mu.Lock()
	tracker.refreshLocked(started)
	tracker.writeLocked()
	tracker.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	go func() {
		defer close(tracker.done)
		ticker := time.NewTicker(progressEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tracker.stop:
				return
			case <-ticker.C:
				tracker.poll()
			}
		}
	}()
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			cancel()
			close(tracker.stop)
			<-tracker.done
			tracker.poll()
		})
	}
	return tracker, stop
}

// NoteArtifacts records a changed artifact digest set as actual progress.
func (t *progressTracker) NoteArtifacts(artifacts []Artifact) {
	if t == nil {
		return
	}
	names := make([]string, 0, len(artifacts))
	for _, artifact := range artifacts {
		names = append(names, artifact.Path)
		if len(names) == 5 {
			break
		}
	}
	detail := strings.Join(names, ",")
	if len(artifacts) > 5 {
		detail += fmt.Sprintf(",+%d", len(artifacts)-5)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.markProgressLocked(t.now(), "artifact.changed", detail)
}

func (t *progressTracker) poll() {
	if t == nil {
		return
	}
	now := t.now()
	t.mu.Lock()
	t.pollToolsLocked(now)
	t.pollLivenessLocked(now)
	t.pollWatchdogLocked()
	t.refreshLocked(now)
	t.writeLocked()
	t.mu.Unlock()
}

func (t *progressTracker) pollToolsLocked(now time.Time) {
	if strings.TrimSpace(t.toolsPath) == "" {
		return
	}
	file, err := os.Open(t.toolsPath)
	if err != nil {
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return
	}
	if info.Size() < t.toolOffset {
		t.toolOffset = 0
		t.toolPartial = ""
	}
	if _, err := file.Seek(t.toolOffset, 0); err != nil {
		return
	}
	buf := make([]byte, 0, 64<<10)
	tmp := make([]byte, 64<<10)
	for {
		n, err := file.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
		}
		if err != nil || n == 0 {
			break
		}
		if len(buf) > 4<<20 {
			break
		}
	}
	if len(buf) == 0 {
		return
	}
	t.toolOffset += int64(len(buf))
	text := t.toolPartial + string(buf)
	lines := strings.Split(text, "\n")
	t.toolPartial = lines[len(lines)-1]
	for _, raw := range lines[:len(lines)-1] {
		t.observeToolLineLocked(strings.TrimSpace(raw), now)
	}
}

func (t *progressTracker) observeToolLineLocked(line string, now time.Time) {
	if line == "" || line[0] != '{' {
		return
	}
	var row struct {
		Instance string `json:"instance"`
		CallID   string `json:"callId"`
		Tool     string `json:"tool"`
		Phase    string `json:"phase"`
		TS       string `json:"ts"`
	}
	if json.Unmarshal([]byte(line), &row) != nil || row.CallID == "" {
		return
	}
	if t.instance != "" && row.Instance != "" && row.Instance != t.instance {
		return
	}
	at, _ := parseProgressInstant(row.TS)
	if at.IsZero() {
		at = now
	}
	switch row.Phase {
	case "start", "input":
		call := t.toolOpen[row.CallID]
		if call.Tool == "" {
			call.Tool = row.Tool
		}
		if call.Started.IsZero() {
			call.Started = at
		}
		if call.Started.IsZero() {
			call.Started = now
		}
		t.toolOpen[row.CallID] = call
	case "end":
		delete(t.toolOpen, row.CallID)
		t.toolFeed = true
		if row.Tool == "" {
			row.Tool = "tool"
		}
		t.markProgressLocked(at, "tool.completed", row.Tool)
	}
}

func (t *progressTracker) pollLivenessLocked(now time.Time) {
	if strings.TrimSpace(t.stateDir) == "" {
		return
	}
	body, err := os.ReadFile(filepath.Join(t.stateDir, "liveness.json"))
	if err != nil || len(body) == 0 || len(body) > 1<<20 {
		return
	}
	var row progressLiveness
	if json.Unmarshal(body, &row) != nil || row.Instance != t.instance {
		return
	}
	if row.LastActivityAt != "" {
		t.record.LastActivityAt = row.LastActivityAt
	}
	if row.SinceStart.Turns > t.lastTurns {
		t.lastTurns = row.SinceStart.Turns
		at, _ := parseProgressInstant(row.TS)
		if at.IsZero() {
			at = now
		}
		t.markProgressLocked(at, "turn.completed", fmt.Sprintf("turns=%d", t.lastTurns))
	}
	// Only use Blesbok's ended-tool counter as a fallback when Hartebeest could
	// not read the tool feed directly; otherwise both would count the same call.
	if !t.toolFeed && row.SinceStart.EndedToolCalls != nil && *row.SinceStart.EndedToolCalls > t.lastEnded {
		t.lastEnded = *row.SinceStart.EndedToolCalls
		at, _ := parseProgressInstant(row.TS)
		if at.IsZero() {
			at = now
		}
		t.markProgressLocked(at, "tool.completed", fmt.Sprintf("endedToolCalls=%d", t.lastEnded))
	}
}

func (t *progressTracker) pollWatchdogLocked() {
	if strings.TrimSpace(t.stateDir) == "" {
		return
	}
	body, err := os.ReadFile(filepath.Join(t.stateDir, "watchdog.json"))
	if err != nil || len(body) == 0 || len(body) > 1<<20 {
		return
	}
	var marker struct {
		Instance string `json:"instance"`
		Reason   string `json:"reason"`
		Detail   string `json:"detail"`
	}
	if json.Unmarshal(body, &marker) != nil {
		return
	}
	if marker.Instance != "" && t.instance != "" && marker.Instance != t.instance {
		return
	}
	if strings.TrimSpace(marker.Reason) != "" {
		t.watchdogReason = marker.Reason
		t.watchdogDetail = marker.Detail
	}
}

func (t *progressTracker) markProgressLocked(at time.Time, kind, detail string) {
	if at.IsZero() {
		at = t.now()
	}
	t.record.ProgressSeq++
	if t.record.LastProgressAt == "" || at.After(parseProgressInstantOrZero(t.record.LastProgressAt)) {
		t.record.LastProgressAt = at.UTC().Format(time.RFC3339Nano)
	}
	t.record.LastProgressKind = kind
	t.record.LastProgressDetail = detail
	t.refreshLocked(t.now())
	t.writeLocked()
}

func (t *progressTracker) refreshLocked(now time.Time) {
	t.record.TS = now.UTC().Format(time.RFC3339Nano)
	t.record.IdleTimeoutMs = t.idleTimeout.Milliseconds()
	t.record.ToolTimeoutMs = t.toolTimeout.Milliseconds()
	t.record.OpenTool = ""
	t.record.OpenToolStartedAt = ""
	t.record.OpenToolAgeMs = 0
	var openStarted time.Time
	for _, call := range t.toolOpen {
		if call.Started.After(openStarted) {
			openStarted = call.Started
			t.record.OpenTool = call.Tool
		}
	}
	timeout := parseProgressInstantOrZero(t.record.LastProgressAt).Add(t.idleTimeout)
	reason := "idle-timeout"
	if !openStarted.IsZero() {
		t.record.OpenToolStartedAt = openStarted.UTC().Format(time.RFC3339Nano)
		if age := now.Sub(openStarted); age > 0 {
			t.record.OpenToolAgeMs = age.Milliseconds()
		}
		timeout = openStarted.Add(t.toolTimeout)
		reason = "idle-timeout"
	}
	if t.watchdogReason != "" {
		timeout = now
		reason = t.watchdogReason
	}
	if !t.maxDurationAt.IsZero() {
		t.record.MaxDurationAt = t.maxDurationAt.UTC().Format(time.RFC3339Nano)
		if timeout.After(t.maxDurationAt) {
			timeout = t.maxDurationAt
			reason = "max-duration"
		}
	}
	if !timeout.IsZero() {
		t.record.TimeoutAt = timeout.UTC().Format(time.RFC3339Nano)
		t.record.TimeoutReason = reason
	}
}

func (t *progressTracker) writeLocked() {
	if strings.TrimSpace(t.stateDir) == "" {
		return
	}
	encoded, err := json.Marshal(t.record)
	if err != nil {
		return
	}
	encoded = append(encoded, '\n')
	if err := os.MkdirAll(t.stateDir, 0o700); err != nil {
		return
	}
	temporary, err := os.CreateTemp(t.stateDir, ".progress-*.tmp")
	if err != nil {
		return
	}
	name := temporary.Name()
	if _, err := temporary.Write(encoded); err != nil {
		temporary.Close()
		_ = os.Remove(name)
		return
	}
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		_ = os.Remove(name)
		return
	}
	if err := temporary.Close(); err != nil {
		_ = os.Remove(name)
		return
	}
	if err := os.Rename(name, filepath.Join(t.stateDir, "progress.json")); err != nil {
		_ = os.Remove(name)
	}
}

func parseProgressInstant(raw string) (time.Time, bool) {
	if strings.TrimSpace(raw) == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			return time.Time{}, false
		}
	}
	return parsed, true
}

func parseProgressInstantOrZero(raw string) time.Time {
	parsed, _ := parseProgressInstant(raw)
	return parsed
}

// effectiveStateDir resolves the issue state directory the same way the
// workflow and lease snapshots do.
func effectiveStateDir(planning planningRecord) string {
	stateDir := strings.TrimSpace(planning.StateDir)
	if stateDir == "" && strings.TrimSpace(planning.IssueDir) != "" {
		stateDir = filepath.Join(planning.IssueDir, "state")
	}
	return stateDir
}
