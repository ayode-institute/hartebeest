// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// nudgeSession answers turn counts and records the steers it receives. The first
// count is the baseline; later counts grow, which is what a step that keeps
// working without checkpointing looks like.
type nudgeSession struct {
	mu     sync.Mutex
	steers []string
	counts []int
	reads  atomic.Int64
}

func (s *nudgeSession) setCounts(counts []int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counts = counts
}

func (s *nudgeSession) handler() http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(request.URL.Path, "/prompt") {
			body, _ := io.ReadAll(request.Body)
			s.mu.Lock()
			s.steers = append(s.steers, string(body))
			s.mu.Unlock()
			_, _ = writer.Write([]byte(`{"data":{"id":"msg_nudge"}}`))
			return
		}
		index := int(s.reads.Add(1)) - 1
		s.mu.Lock()
		turns := s.counts[len(s.counts)-1]
		if index < len(s.counts) {
			turns = s.counts[index]
		}
		s.mu.Unlock()
		messages := make([]map[string]any, 0, turns)
		for i := 0; i < turns; i++ {
			messages = append(messages, map[string]any{"id": "msg_" + string(rune('a'+i%26)), "finish": "stop", "text": ""})
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"data": messages})
	})
}

func startNudge(t *testing.T, session *nudgeSession, interval time.Duration, turns, limit int, spacing time.Duration) (string, func(), *Journal) {
	t.Helper()
	previousInterval, previousTurns, previousLimit, previousSpacing := nudgeInterval, nudgeTurns, nudgeLimit, nudgeSpacing
	nudgeInterval, nudgeTurns, nudgeLimit, nudgeSpacing = interval, turns, limit, spacing
	t.Cleanup(func() {
		nudgeInterval, nudgeTurns, nudgeLimit, nudgeSpacing = previousInterval, previousTurns, previousLimit, previousSpacing
	})

	server := httptest.NewServer(session.handler())
	t.Cleanup(server.Close)
	runDir := t.TempDir()
	path := filepath.Join(runDir, "journal.jsonl")
	journal, err := OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	stop := watchNudge(context.Background(), journal, path, Entry{
		RunID: "run-nudge", StepID: "planned-1", State: "planned", Agent: "agent-planning",
		InstanceRunDir: runDir,
	}, sessionClient{URL: server.URL, SessionID: "ses_1", Password: "pw"})
	return path, stop, journal
}

func waitForNudge(t *testing.T, journal *Journal, want int) []Entry {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var steers []Entry
		for _, entry := range journal.Entries() {
			if entry.Outcome == "steer" {
				steers = append(steers, entry)
			}
		}
		if len(steers) >= want {
			return steers
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

// A step that completes the budget of turns without a checkpoint is told so,
// once, at a turn boundary.
func TestNudgeAsksForACheckpointAfterTheBudget(t *testing.T) {
	session := &nudgeSession{counts: []int{3, 6, 6, 6}}
	_, stop, journal := startNudge(t, session, 20*time.Millisecond, 3, 3, 0)
	defer stop()

	steers := waitForNudge(t, journal, 1)
	if len(steers) != 1 {
		t.Fatalf("no nudge was issued: %+v", journal.Entries())
	}
	record := steers[0].Steer
	if record == nil || !record.Nudge || record.InboxID != "msg_nudge" {
		t.Fatalf("nudge row: %+v", record)
	}
	if !strings.Contains(record.Text, "checkpoint") || !strings.Contains(record.Text, "stage: draft") {
		t.Fatalf("the nudge does not ask for a checkpoint: %s", record.Text)
	}
	if len(session.steers) != 1 || !strings.Contains(session.steers[0], `"delivery":"steer"`) {
		t.Fatalf("the steer was not delivered as a steer: %v", session.steers)
	}
}

// A step that checkpoints is not nagged. The progress row is the evidence the
// budget was honoured, so the nudge must read it rather than the turn count.
func TestNudgeStaysSilentWhenACheckpointAppears(t *testing.T) {
	session := &nudgeSession{counts: []int{3}}
	_, stop, journal := startNudge(t, session, 60*time.Millisecond, 3, 3, 0)
	defer stop()

	// The instance settles first, then it checkpoints, then its turns grow. The
	// budget restarts at the checkpoint rather than at the instance's start, which
	// is the whole difference between "working and recording" and "working blind".
	time.Sleep(150 * time.Millisecond)
	if err := journal.Append(Entry{RunID: "run-nudge", StepID: "planned-1", State: "planned",
		Outcome: "progress", Artifacts: []Artifact{{Path: "plan.md", Bytes: 1, SHA256: "x"}}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	session.setCounts([]int{6})
	time.Sleep(400 * time.Millisecond)
	for _, entry := range journal.Entries() {
		if entry.Outcome == "steer" {
			t.Fatalf("a checkpointing step was nudged: %+v", entry)
		}
	}
	if len(session.steers) != 0 {
		t.Fatalf("a steer was sent: %v", session.steers)
	}
}

// The nudge is bounded: a step that ignores it is nudged at most `limit` times,
// because a harness that nags is a harness whose messages are ignored.
func TestNudgeStopsAtTheLimit(t *testing.T) {
	session := &nudgeSession{counts: []int{0, 3, 6, 9, 12, 15, 18}}
	_, stop, journal := startNudge(t, session, 20*time.Millisecond, 3, 2, 0)
	defer stop()

	time.Sleep(400 * time.Millisecond)
	steers := 0
	for _, entry := range journal.Entries() {
		if entry.Outcome == "steer" {
			steers++
		}
	}
	if steers != 2 {
		t.Fatalf("nudges issued: %d, want 2", steers)
	}
}

// Spacing is the other half of the budget. A step making small tool calls turns
// three times a minute, so the turn budget alone spent every nudge in three
// minutes and left the rest of the visit with no intervention to make.
func TestNudgeRespectsTheSpacingBetweenNudges(t *testing.T) {
	session := &nudgeSession{counts: []int{0, 3, 6, 9, 12, 15, 18, 21, 24}}
	_, stop, journal := startNudge(t, session, 20*time.Millisecond, 3, 3, 5*time.Second)
	defer stop()

	time.Sleep(900 * time.Millisecond)
	steers := 0
	for _, entry := range journal.Entries() {
		if entry.Outcome == "steer" {
			steers++
		}
	}
	if steers > 3 {
		t.Fatalf("nudges issued: %d; the budget is 3", steers)
	}
	if steers != 1 {
		// A five-second spacing inside a 900ms window permits exactly one; a second
		// means the spacing did not apply and the budget would burn in seconds.
		t.Fatalf("nudges issued: %d, want 1 inside the spacing window", steers)
	}
}
