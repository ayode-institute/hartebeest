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
	// gate holds the first tick's turn count until the test closes it, and
	// arrived is closed when that count is requested. A checkpoint written while
	// the count is held is therefore observed in the same sample as the grown
	// count, instead of depending on where a real ticker's phase falls between
	// two sleeps.
	gate    chan struct{}
	arrived chan struct{}
}

func (s *nudgeSession) steersCopy() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.steers...)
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
		if index == 1 && s.gate != nil {
			close(s.arrived)
			<-s.gate
		}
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
	return startNudgeWithPause(t, session, interval, turns, limit, spacing, nil)
}

func startNudgeWithPause(t *testing.T, session *nudgeSession, interval time.Duration, turns, limit int, spacing time.Duration, paused func() bool) (string, func(), *Journal) {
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
	}, sessionClient{URL: server.URL, SessionID: "ses_1", Password: "pw"}, paused)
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

// waitForSamples waits until the watcher has taken at least want turn samples,
// so an assertion about what a sample saw cannot pass because no sample was taken.
func waitForSamples(t *testing.T, session *nudgeSession, want int64) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if session.reads.Load() >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the nudge watcher took %d turn samples, want %d", session.reads.Load(), want)
}

// countSteers is how many nudge rows the journal holds.
func countSteers(journal *Journal) int {
	count := 0
	for _, entry := range journal.Entries() {
		if entry.Outcome == "steer" {
			count++
		}
	}
	return count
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
	if steers := session.steersCopy(); len(steers) != 1 || !strings.Contains(steers[0], `"delivery":"steer"`) {
		t.Fatalf("the steer was not delivered as a steer: %v", steers)
	}
}

// A step that checkpoints is not nagged. The progress row is the evidence the
// budget was honoured, so the nudge must read it rather than the turn count.
//
// The checkpoint and the grown turn count have to be observed in one sample. The
// old version of this test slept 150ms, appended, slept 20ms, and grew the count,
// so a ticker tick landing in that 20ms window sampled the checkpoint at the old
// count; three turns later the nudge fired, which is what the rule says should
// happen. The sample is held open instead, so the ordering is the test's, not the
// scheduler's.
func TestNudgeStaysSilentWhenACheckpointAppears(t *testing.T) {
	session := &nudgeSession{counts: []int{3}, gate: make(chan struct{}), arrived: make(chan struct{})}
	_, stop, journal := startNudge(t, session, 60*time.Millisecond, 3, 3, 0)
	t.Cleanup(stop)
	// The gate is released on every exit path, before the watcher is stopped:
	// cleanups run last-in first-out, so this one runs before the stop above and
	// the watcher is never left waiting on a gate the test forgot to open.
	var release sync.Once
	releaseGate := func() { release.Do(func() { close(session.gate) }) }
	t.Cleanup(releaseGate)

	// The instance settles first, then it checkpoints, then its turns grow. Holding
	// the tick's count until both are in place is what makes the budget restart at
	// the checkpoint rather than at the instance's start.
	select {
	case <-session.arrived:
	case <-time.After(3 * time.Second):
		t.Fatal("the nudge watcher never sampled a turn count")
	}
	if err := journal.Append(Entry{RunID: "run-nudge", StepID: "planned-1", State: "planned",
		Outcome: "progress", Artifacts: []Artifact{{Path: "plan.md", Bytes: 1, SHA256: "x"}}}); err != nil {
		releaseGate()
		t.Fatal(err)
	}
	session.setCounts([]int{6})
	releaseGate()

	// The sample that saw the checkpoint reported six turns — three turns above the
	// instance's start, and the baseline it reset to. The next sample is at the same
	// count, so nothing is due while the checkpoint is the last thing recorded.
	waitForSamples(t, session, 3)
	assertNoSteer(t, journal, session)

	// Two turns past the checkpoint: still inside the budget, and five turns past
	// the instance's start, so a watcher that ignored the progress row would have
	// nudged here.
	session.setCounts([]int{8})
	waitForSamples(t, session, session.reads.Load()+1)
	assertNoSteer(t, journal, session)

	// The checkpoint resets the budget; it does not silence the watcher. Three
	// turns past it the step is nudged, so the silence above is the progress row's
	// doing and not a watcher that stopped judging.
	session.setCounts([]int{9})
	steers := waitForNudge(t, journal, 1)
	if len(steers) != 1 {
		t.Fatalf("no nudge three turns after the checkpoint: %+v", journal.Entries())
	}
	if record := steers[0].Steer; record == nil || !record.Nudge || !strings.Contains(record.Text, "checkpoint") {
		t.Fatalf("nudge row after the checkpoint: %+v", record)
	}
	if delivered := session.steersCopy(); len(delivered) != 1 {
		t.Fatalf("steers sent: %v", delivered)
	}
}

// assertNoSteer fails when the journal or the session holds a nudge.
func assertNoSteer(t *testing.T, journal *Journal, session *nudgeSession) {
	t.Helper()
	for _, entry := range journal.Entries() {
		if entry.Outcome == "steer" {
			t.Fatalf("a checkpointing step was nudged: %+v", entry)
		}
	}
	if steers := session.steersCopy(); len(steers) != 0 {
		t.Fatalf("a steer was sent: %v", steers)
	}
}

// The nudge is bounded: a step that ignores it is nudged at most `limit` times,
// because a harness that nags is a harness whose messages are ignored.
func TestNudgeStopsAtTheLimit(t *testing.T) {
	session := &nudgeSession{counts: []int{0, 3, 6, 9, 12, 15, 18}}
	_, stop, journal := startNudge(t, session, 20*time.Millisecond, 3, 2, 0)
	defer stop()

	// Wait for the two nudges the limit allows, then count turn samples rather
	// than milliseconds: every sample past the second one would issue a third if
	// the limit were not enforced, and a fixed sleep can end before a slow
	// scheduler has delivered even the second.
	if steers := waitForNudge(t, journal, 2); len(steers) != 2 {
		t.Fatalf("nudges issued: %d, want 2", len(steers))
	}
	waitForSamples(t, session, session.reads.Load()+6)
	if steers := countSteers(journal); steers != 2 {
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

	// A five-second spacing permits exactly one nudge while the step keeps turning.
	// Six further samples at a growing count are six nudges if the spacing does not
	// apply; counting them is what the assertion means, and it does not depend on
	// how much wall-clock the first nudge took to arrive.
	if steers := waitForNudge(t, journal, 1); len(steers) != 1 {
		t.Fatalf("nudges issued: %d, want 1 inside the spacing window", len(steers))
	}
	waitForSamples(t, session, session.reads.Load()+6)
	if steers := countSteers(journal); steers != 1 {
		t.Fatalf("nudges issued: %d, want 1 inside the spacing window", steers)
	}
}

// A paused step is not failing to checkpoint, so the watcher must not steer it
// while the pause holds; once resumed, an ordinary over-budget step is nudged.
func TestNudgeStaysSilentWhilePaused(t *testing.T) {
	var paused atomic.Bool
	paused.Store(true)
	session := &nudgeSession{counts: []int{0, 3, 3, 3, 3}}
	_, stop, journal := startNudgeWithPause(t, session, 10*time.Millisecond, 3, 3, 0, paused.Load)
	defer stop()
	waitForSamples(t, session, 1)
	time.Sleep(60 * time.Millisecond)
	if steers := countSteers(journal); steers != 0 {
		t.Fatalf("a paused step was nudged %d times", steers)
	}
	if delivered := session.steersCopy(); len(delivered) != 0 {
		t.Fatalf("a paused step received steers: %v", delivered)
	}
	paused.Store(false)
	if steers := waitForNudge(t, journal, 1); len(steers) != 1 {
		t.Fatalf("a resumed step was not nudged: %v", steers)
	}
}
