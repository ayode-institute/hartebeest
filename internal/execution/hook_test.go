// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/reply"
)

// hookSession serves a sequence of assistant turns and records the steers it receives.
type hookSession struct {
	turns   []string
	call    int64
	mu      sync.Mutex
	steered []string
}

func (h *hookSession) handler() http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if request.Method == http.MethodPost {
			var body struct {
				Text     string `json:"text"`
				Delivery string `json:"delivery"`
			}
			_ = json.NewDecoder(request.Body).Decode(&body)
			h.mu.Lock()
			h.steered = append(h.steered, body.Delivery+"|"+body.Text)
			h.mu.Unlock()
			_, _ = writer.Write([]byte(`{"data":{"id":"msg_steer"}}`))
			return
		}
		// The turn index follows the number of instructions delivered, not the number
		// of reads: the reader polls, and a poll must not consume the next answer.
		_ = atomic.AddInt64(&h.call, 1)
		h.mu.Lock()
		n := len(h.steered)
		h.mu.Unlock()
		turn := n
		if turn >= len(h.turns) {
			turn = len(h.turns) - 1
		}
		payload, _ := json.Marshal(map[string]any{"data": []map[string]any{
			// Every turn carries its own identity, as the runtime's do. A re-ask
			// must wait for the turn after the refused one, not read msg_1 again.
			{"id": fmt.Sprintf("msg_%d", n+1), "type": "assistant", "finish": "stop", "text": h.turns[turn]},
		}})
		_, _ = writer.Write(payload)
	})
}

func firstAnswer(t *testing.T, source *reply.HTTP) reply.Answer {
	t.Helper()
	answer, err := source.LastAssistantAnswer(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return answer
}

// The seam: a reply refused for its form is re-asked with the validator's own
// sentence, so a visit is not spent on a missing bracket.
func TestARefusedReplyIsReaskedWithTheRefusal(t *testing.T) {
	runDir := t.TempDir()
	artifact := filepath.Join(runDir, "verdict.json")
	if err := os.WriteFile(artifact, []byte(`{"routing":"revise"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	good := `{"version":1,"step":"plan-reviewed-9","evidence":[{"name":"plan-review.verdict","artifact":"` + artifact + `"}],"handoff":{"to":"planned","for":"agent-planning","summary":"s"}}`
	bad := `{"version":1,"step":"plan-reviewed-9","evidence":[{"name":"plan-review.verdict","artifact":"` + artifact + `"}`
	session := &hookSession{turns: []string{bad, good}}
	server := httptest.NewServer(session.handler())
	defer server.Close()

	journal, err := OpenJournal(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	state := machine.State{Exit: []string{"plan-review.verdict"}}
	source := &reply.HTTP{URL: server.URL, SessionID: "ses_hook", IdleTimeout: 5 * time.Second, Poll: 10 * time.Millisecond}
	first := firstAnswer(t, source)
	raw, err := reaskInvalidReply(context.Background(), source,
		sessionClient{URL: server.URL, SessionID: "ses_hook"},
		first.Text, first.ID, "plan-reviewed-9", "plan-reviewed", state, runDir, runDir, runDir, journal,
		Entry{RunID: "run-hook", StepID: "plan-reviewed-9", State: "plan-reviewed"}, nil, false, false)
	if err != nil {
		t.Fatalf("re-ask: %v", err)
	}
	if !strings.Contains(string(raw), `"handoff"`) {
		t.Fatalf("the second answer was not read: %s", raw)
	}
	session.mu.Lock()
	steered := session.steered
	session.mu.Unlock()
	if len(steered) != 1 || !strings.HasPrefix(steered[0], "steer|") {
		t.Fatalf("the instance was not steered: %v", steered)
	}
	if !strings.Contains(steered[0], "Your reply was refused") {
		t.Fatalf("the instruction does not name the refusal: %s", steered[0])
	}
	recorded := 0
	for _, entry := range journal.Entries() {
		if entry.Steer != nil && entry.Steer.Hook == hookReplyValidator {
			recorded++
			if !entry.Steer.Delivered {
				t.Fatal("a delivered instruction is recorded as undelivered")
			}
			if entry.Reason == "" {
				t.Fatal("the record does not say what was refused")
			}
		}
	}
	if recorded != 1 {
		t.Fatalf("interventions recorded = %d, want 1", recorded)
	}
}

// A state that disables the judgment hook is not asked to meet the state's
// requirements: a mechanically sound reply passes untouched, with no steer.
func TestAStateMayDisableTheJudgmentHook(t *testing.T) {
	runDir := t.TempDir()
	artifact := filepath.Join(runDir, "x.json")
	if err := os.WriteFile(artifact, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	good := `{"version":1,"step":"planned-1","evidence":[{"name":"x","artifact":"` + artifact + `"}]}`
	session := &hookSession{turns: []string{good, good}}
	server := httptest.NewServer(session.handler())
	defer server.Close()
	journal, err := OpenJournal(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	source := &reply.HTTP{URL: server.URL, SessionID: "ses_hook", IdleTimeout: 2 * time.Second, Poll: 10 * time.Millisecond}
	first := firstAnswer(t, source)
	raw, err := reaskInvalidReply(context.Background(), source,
		sessionClient{URL: server.URL, SessionID: "ses_hook"}, first.Text, first.ID,
		"planned-1", "planned", machine.State{OnExit: hookNone, Exit: []string{"x"}}, runDir, runDir, runDir, journal,
		Entry{RunID: "run-hook", StepID: "planned-1", State: "planned"}, nil, false, false)
	if err != nil || string(raw) != good {
		t.Fatalf("a disabled judgment hook changed a sound reply: %q %v", raw, err)
	}
	if len(session.steered) != 0 {
		t.Fatalf("a disabled judgment hook steered a sound reply: %v", session.steered)
	}
}

// The shape check is not the judgment hook. A malformed reply is refused with the
// sentence that names the fix even in a state that declared no hook (#8382) - the
// alternative is spending a visit on a missing field and reporting it hours later.
func TestAHooklessStateStillReasksAMalformedReply(t *testing.T) {
	runDir := t.TempDir()
	artifact := filepath.Join(runDir, "x.json")
	if err := os.WriteFile(artifact, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	good := `{"version":1,"step":"planned-1","evidence":[{"name":"x","artifact":"` + artifact + `"}]}`
	session := &hookSession{turns: []string{`{"version":1}`, good}}
	server := httptest.NewServer(session.handler())
	defer server.Close()
	journal, err := OpenJournal(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	source := &reply.HTTP{URL: server.URL, SessionID: "ses_hook", IdleTimeout: 2 * time.Second, Poll: 10 * time.Millisecond}
	first := firstAnswer(t, source)
	raw, err := reaskInvalidReply(context.Background(), source,
		sessionClient{URL: server.URL, SessionID: "ses_hook"}, first.Text, first.ID,
		"planned-1", "planned", machine.State{OnExit: hookNone, Exit: []string{"x"}}, runDir, runDir, runDir, journal,
		Entry{RunID: "run-hook", StepID: "planned-1", State: "planned"}, nil, false, false)
	if err != nil {
		t.Fatalf("re-ask in a hookless state: %v", err)
	}
	if string(raw) != good {
		t.Fatalf("the corrected answer was not read: %s", raw)
	}
	if len(session.steered) != 1 {
		t.Fatalf("steers = %v, want one refusal", session.steered)
	}
}

// The judge is consulted only after the answer is mechanically sound, and instructing
// sends the same node back with the judge's own instruction.
func TestTheJudgeIsConsultedOnlyForAValidAnswer(t *testing.T) {
	runDir := t.TempDir()
	artifact := filepath.Join(runDir, "verdict.json")
	if err := os.WriteFile(artifact, []byte(`{"routing":"revise"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	good := `{"version":1,"step":"plan-reviewed-9","evidence":[{"name":"plan-review.verdict","artifact":"` + artifact + `"}],"handoff":{"to":"planned","for":"agent-planning","summary":"s"}}`
	session := &hookSession{turns: []string{good, good}}
	server := httptest.NewServer(session.handler())
	defer server.Close()
	journal, err := OpenJournal(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	source := &reply.HTTP{URL: server.URL, SessionID: "ses_hook", IdleTimeout: 5 * time.Second, Poll: 10 * time.Millisecond}

	asked := 0
	refused := 0
	judge := func([]byte) (*TransitionValidatorDecision, error) {
		asked++
		if asked == 1 {
			refused++
			return &TransitionValidatorDecision{V: 1, Decision: transitionValidatorInstruct,
				Reason: "the verdict does not show the finding count", Instruction: "state the finding count in the verdict"}, nil
		}
		return &TransitionValidatorDecision{V: 1, Decision: transitionValidatorPass}, nil
	}
	first := firstAnswer(t, source)
	if _, err := reaskInvalidReply(context.Background(), source,
		sessionClient{URL: server.URL, SessionID: "ses_hook"}, first.Text, first.ID,
		"plan-reviewed-9", "plan-reviewed", machine.State{OnExit: hookTransitionValidator, Exit: []string{"plan-review.verdict"}},
		runDir, runDir, runDir, journal,
		Entry{RunID: "run-hook", StepID: "plan-reviewed-9", State: "plan-reviewed"}, judge, false, false); err != nil {
		t.Fatalf("judge path: %v", err)
	}
	if asked != 2 || refused != 1 {
		t.Fatalf("judge asked %d times (%d refusals), want 2 and 1", asked, refused)
	}
	session.mu.Lock()
	steered := session.steered
	session.mu.Unlock()
	if len(steered) != 1 || !strings.Contains(steered[0], "state the finding count in the verdict") {
		t.Fatalf("the judge's instruction was not delivered: %v", steered)
	}

	// A judge is never asked about an answer that does not parse.
	session2 := &hookSession{turns: []string{`{"version":1`}}
	server2 := httptest.NewServer(session2.handler())
	defer server2.Close()
	source2 := &reply.HTTP{URL: server2.URL, SessionID: "ses_hook", IdleTimeout: 2 * time.Second, Poll: 10 * time.Millisecond}
	asked2 := 0
	probe := func([]byte) (*TransitionValidatorDecision, error) { asked2++; return nil, nil }
	first2 := firstAnswer(t, source2)
	if _, err := reaskInvalidReply(context.Background(), source2,
		sessionClient{URL: server2.URL, SessionID: "ses_hook"}, first2.Text, first2.ID,
		"plan-reviewed-9", "plan-reviewed", machine.State{OnExit: hookTransitionValidator, Exit: []string{"plan-review.verdict"}},
		runDir, runDir, runDir, journal,
		Entry{RunID: "run-hook", StepID: "plan-reviewed-9", State: "plan-reviewed"}, probe, false, false); err != nil {
		t.Fatalf("invalid answer: %v", err)
	}
	if asked2 != 0 {
		t.Fatalf("the judge was asked to adjudicate an unparseable answer (%d times)", asked2)
	}
}

// A judge that cannot answer lets the transition through — and says so. A seam that
// fails silently is indistinguishable from a state that named no seam, which is how
// the transition validator spent its whole life failing to launch while every transition read
// as judged.
func TestAJudgeThatCannotAnswerIsOnTheRecord(t *testing.T) {
	runDir := t.TempDir()
	artifact := filepath.Join(runDir, "verdict.json")
	if err := os.WriteFile(artifact, []byte(`{"routing":"revise"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	good := `{"version":1,"step":"plan-reviewed-9","evidence":[{"name":"plan-review.verdict","artifact":"` + artifact + `"}],"handoff":{"to":"planned","for":"agent-planning","summary":"s"}}`
	session := &hookSession{turns: []string{good}}
	server := httptest.NewServer(session.handler())
	defer server.Close()
	journal, err := OpenJournal(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	source := &reply.HTTP{URL: server.URL, SessionID: "ses_hook", IdleTimeout: 2 * time.Second, Poll: 10 * time.Millisecond}
	judge := func([]byte) (*TransitionValidatorDecision, error) {
		return nil, errors.New("klipspringer refused the launch: invalid command arguments")
	}
	first := firstAnswer(t, source)
	raw, err := reaskInvalidReply(context.Background(), source,
		sessionClient{URL: server.URL, SessionID: "ses_hook"}, first.Text, first.ID,
		"plan-reviewed-9", "plan-reviewed", machine.State{OnExit: hookTransitionValidator, Exit: []string{"plan-review.verdict"}},
		runDir, runDir, runDir, journal,
		Entry{RunID: "run-hook", StepID: "plan-reviewed-9", State: "plan-reviewed"}, judge, false, false)
	if err != nil {
		t.Fatalf("a judge that cannot answer stopped the step: %v", err)
	}
	if string(raw) != good {
		t.Fatalf("the transition's answer changed: %q", raw)
	}
	session.mu.Lock()
	steered := len(session.steered)
	session.mu.Unlock()
	if steered != 0 {
		t.Fatalf("a judge that cannot answer steered the instance: %d", steered)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := OpenJournalRead(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	list := entries.Entries()
	if len(list) != 1 || list[0].Outcome != "hook-failed" || !strings.Contains(list[0].Reason, "invalid command arguments") {
		t.Fatalf("the failed judge is not on the record: %+v", list)
	}
}

// The race this seam exists to remove: the refused answer is still the newest
// turn while the steered turn is being produced. The hook must wait for the new
// turn, not read the refusal again and stop the session.
func TestReaskWaitsForTheTurnTheSteerProduces(t *testing.T) {
	runDir := t.TempDir()
	artifact := filepath.Join(runDir, "verdict.json")
	if err := os.WriteFile(artifact, []byte(`{"routing":"revise"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	good := `{"version":1,"step":"plan-reviewed-9","evidence":[{"name":"plan-review.verdict","artifact":"` + artifact + `"}],"handoff":{"to":"planned","for":"agent-planning","summary":"s"}}`
	bad := `{"version":1,"step":"plan-reviewed-9","evidence":`
	var steered atomic.Bool
	var afterSteer atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if request.Method == http.MethodPost {
			steered.Store(true)
			_, _ = writer.Write([]byte(`{"data":{"id":"msg_steer"}}`))
			return
		}
		if !steered.Load() {
			_, _ = writer.Write([]byte(`{"data":[{"id":"msg_refused","type":"assistant","finish":"stop","text":` + strconv.Quote(bad) + `}]}`))
			return
		}
		// The steered turn takes a few polls to appear; until it does, the refused
		// turn is still the newest one.
		if afterSteer.Add(1) < 4 {
			_, _ = writer.Write([]byte(`{"data":[{"id":"msg_refused","type":"assistant","finish":"stop","text":` + strconv.Quote(bad) + `}]}`))
			return
		}
		_, _ = writer.Write([]byte(`{"data":[{"id":"msg_answered","type":"assistant","finish":"stop","text":` + strconv.Quote(good) + `}]}`))
	}))
	defer server.Close()
	journal, err := OpenJournal(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	source := &reply.HTTP{URL: server.URL, SessionID: "ses_hook", IdleTimeout: 2 * time.Second, Poll: 10 * time.Millisecond}
	first := firstAnswer(t, source)
	raw, err := reaskInvalidReply(context.Background(), source,
		sessionClient{URL: server.URL, SessionID: "ses_hook"}, first.Text, first.ID,
		"plan-reviewed-9", "plan-reviewed", machine.State{Exit: []string{"plan-review.verdict"}},
		runDir, runDir, runDir, journal,
		Entry{RunID: "run-hook", StepID: "plan-reviewed-9", State: "plan-reviewed"}, nil, false, false)
	if err != nil {
		t.Fatalf("re-ask: %v", err)
	}
	if string(raw) != good {
		t.Fatalf("the steered answer was not read: %q", raw)
	}
	if afterSteer.Load() < 4 {
		t.Fatalf("the hook read the refused turn %d times and did not wait for the new one", afterSteer.Load())
	}
}

// The stop a missing steered turn produces is infrastructure, so the relaunch
// fallback can run it again without spending the state's work budget.
func TestAnUnansweredSteerIsInfrastructure(t *testing.T) {
	cause := infrastructure(fmt.Errorf("%w: %v", errSteerUnanswered, errors.New("session closed")))
	if !errors.Is(cause, errSteerUnanswered) {
		t.Fatal("the unanswered-steer marker was lost")
	}
	if classifyFailure(cause) != failureInfrastructure {
		t.Fatalf("failure = %q, want infrastructure", classifyFailure(cause))
	}
}
