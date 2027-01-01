// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package reply

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func server(t *testing.T, respond func(call int) string) *httptest.Server {
	t.Helper()
	var calls atomic.Int64
	handler := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(respond(int(calls.Add(1)))))
	}))
	t.Cleanup(handler.Close)
	return handler
}

func TestLastAssistantWaitsThroughToolCallTurns(t *testing.T) {
	handler := server(t, func(call int) string {
		if call < 3 {
			return `{"data":[{"id":"msg_tool","type":"assistant","finish":"tool-calls","text":"working"}]}`
		}
		return `{"data":[{"id":"msg_final","type":"assistant","finish":"stop","text":"{\"version\":1}"},{"id":"msg_tool","type":"assistant","finish":"tool-calls","text":"working"}]}`
	})
	reader := &HTTP{URL: handler.URL, SessionID: "ses_fixture", IdleTimeout: 2 * time.Second, Poll: 10 * time.Millisecond}
	text, err := reader.LastAssistant(context.Background())
	if err != nil || string(text) != `{"version":1}` {
		t.Fatalf("reply: %q %v", text, err)
	}
}

func TestLastAssistantAbandonsOnlyAfterInactivity(t *testing.T) {
	handler := server(t, func(int) string {
		return `{"data":[{"id":"msg_tool","type":"assistant","finish":"tool-calls","text":"working"}]}`
	})
	reader := &HTTP{URL: handler.URL, SessionID: "ses_fixture", IdleTimeout: 150 * time.Millisecond, Poll: 10 * time.Millisecond}
	started := time.Now()
	_, err := reader.LastAssistant(context.Background())
	elapsed := time.Since(started)
	if err == nil || !strings.Contains(err.Error(), "150ms") {
		t.Fatalf("idle timeout: %v", err)
	}
	if elapsed < 140*time.Millisecond {
		t.Fatalf("abandoned after %s, before the inactivity window", elapsed)
	}
}

// A turn cut off at the model's output limit did not finish. Reporting it as a
// JSON problem hides the cause; the step must name the truncation.
func TestLastAssistantNamesATruncatedTurn(t *testing.T) {
	handler := server(t, func(int) string {
		return `{"data":[{"id":"msg_cut","type":"assistant","finish":"length","text":"Now I will write the plan"}]}`
	})
	reader := &HTTP{URL: handler.URL, SessionID: "ses_fixture", IdleTimeout: 10 * time.Second, Poll: 10 * time.Millisecond}
	started := time.Now()
	_, err := reader.LastAssistant(context.Background())
	if err == nil || !strings.Contains(err.Error(), "truncated at the model's output limit") {
		t.Fatalf("truncated turn: %v", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("a truncated turn was waited out for %s", elapsed)
	}
}

// The runtime carries the gateway's explanation on the message. A refusal that
// says only finish="error" sends the next reader digging through gateway traces
// for a sentence that was already in the reply.
func TestLastAssistantNamesTheRuntimeError(t *testing.T) {
	handler := server(t, func(int) string {
		return `{"data":[{"id":"msg_err","type":"assistant","finish":"error",` +
			`"error":{"message":"all model choices for agent x failed: empty_completion","type":"all_providers_failed"}}]}`
	})
	reader := &HTTP{URL: handler.URL, SessionID: "ses_fixture", IdleTimeout: 5 * time.Second, Poll: 10 * time.Millisecond}
	_, err := reader.LastAssistant(context.Background())
	if err == nil {
		t.Fatal("an errored turn was accepted")
	}
	for _, want := range []string{"all_providers_failed", "empty_completion"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal should carry %q: %v", want, err)
		}
	}
}

// An older finished turn is history: it must never be read as the result of a
// session whose newest turn is still in progress.
func TestLastAssistantNeverReturnsAnOlderTurn(t *testing.T) {
	handler := server(t, func(int) string {
		return `{"data":[{"id":"msg_tool","type":"assistant","finish":"tool-calls","text":"working"},` +
			`{"id":"msg_stale","type":"assistant","finish":"stop","text":"an answer the agent has moved past"}]}`
	})
	reader := &HTTP{URL: handler.URL, SessionID: "ses_fixture", IdleTimeout: 150 * time.Millisecond, Poll: 10 * time.Millisecond}
	text, err := reader.LastAssistant(context.Background())
	if err == nil {
		t.Fatalf("a stale turn was returned: %q", text)
	}
}

func TestLastAssistantHonoursAnOptionalHardCap(t *testing.T) {
	handler := server(t, func(int) string {
		return `{"data":[{"id":"msg_` + time.Now().Format("150405.000000000") + `","type":"assistant","finish":"tool-calls","text":"working"}]}`
	})
	reader := &HTTP{URL: handler.URL, SessionID: "ses_fixture", IdleTimeout: 10 * time.Second, MaxDuration: 120 * time.Millisecond, Poll: 10 * time.Millisecond}
	started := time.Now()
	_, err := reader.LastAssistant(context.Background())
	if err == nil || !strings.Contains(err.Error(), "hard cap") {
		t.Fatalf("hard cap: %v", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("hard cap ignored: %s", elapsed)
	}
}

func TestLastAssistantFailsFastOnAuthentication(t *testing.T) {
	handler := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(handler.Close)
	reader := &HTTP{URL: handler.URL, SessionID: "ses_fixture", IdleTimeout: 5 * time.Second, Poll: 10 * time.Millisecond}
	started := time.Now()
	if _, err := reader.LastAssistant(context.Background()); err == nil {
		t.Fatal("401 accepted")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("401 retried for %s", elapsed)
	}
}

// Progress is any observable work, not only answer text. A turn at a high
// reasoning effort streams thinking for minutes with a null content, and a live
// review was refused at its 20-minute window while that thinking was arriving:
// the reasoning phase was real work the reader could not see.
func TestLastAssistantWaitsThroughAReasoningOnlyTurn(t *testing.T) {
	const idle = 120 * time.Millisecond
	started := time.Now()
	handler := server(t, func(call int) string {
		if time.Since(started) > 3*idle {
			return `{"data":[{"id":"msg_think","type":"assistant","finish":"stop",` +
				`"reasoning":"ready to answer","text":"{\"version\":1}"}]}`
		}
		// No text at all: the only thing that grows is the reasoning stream.
		return `{"data":[{"id":"msg_think","type":"assistant","finish":"tool-calls","reasoning":"` +
			strings.Repeat("thinking ", call) + `"}]}`
	})
	reader := &HTTP{URL: handler.URL, SessionID: "ses_fixture", IdleTimeout: idle, Poll: 10 * time.Millisecond}
	text, err := reader.LastAssistant(context.Background())
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("a reasoning phase outlasting the %s window was refused: %v", idle, err)
	}
	if string(text) != `{"version":1}` {
		t.Fatalf("reply: %q", text)
	}
	if elapsed < 2*idle {
		t.Fatalf("returned after %s; the reasoning phase must outlast the %s window", elapsed, idle)
	}
}

// The same applies to tool calls: a turn that is issuing tools is working, even
// before a result arrives and while its content is still empty.
func TestLastAssistantWaitsThroughGrowingToolActivity(t *testing.T) {
	const idle = 120 * time.Millisecond
	started := time.Now()
	handler := server(t, func(call int) string {
		if time.Since(started) > 3*idle {
			return `{"data":[{"id":"msg_tools","type":"assistant","finish":"stop","text":"{\"version\":1}"}]}`
		}
		parts := make([]string, 0, call)
		for index := 0; index < call; index++ {
			parts = append(parts, fmt.Sprintf(`{"type":"tool","toolCallId":"call_%d","toolName":"read"}`, index))
		}
		return `{"data":[{"id":"msg_tools","type":"assistant","finish":"tool-calls","content":[` +
			strings.Join(parts, ",") + `]}]}`
	})
	reader := &HTTP{URL: handler.URL, SessionID: "ses_fixture", IdleTimeout: idle, Poll: 10 * time.Millisecond}
	text, err := reader.LastAssistant(context.Background())
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("growing tool activity across the %s window was refused: %v", idle, err)
	}
	if string(text) != `{"version":1}` {
		t.Fatalf("reply: %q", text)
	}
	if elapsed < 2*idle {
		t.Fatalf("returned after %s; the tool phase must outlast the %s window", elapsed, idle)
	}
}

// Both provider field names for thinking, and every tool-part shape the runtimes
// emit, must register as work — an accessor that silently reads only one of them
// restores the original false stall.
func TestProgressSignalsReadBothFieldNamesAndToolShapes(t *testing.T) {
	body := `{"reasoning":"alpha","reasoning_content":"beta","content":[` +
		`{"type":"tool","toolCallId":"call_1"},{"type":"tool-call"},{"type":"tool_use"},{"type":"text","text":"x"}]}`
	var decoded message
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got := decoded.reasoning(); got != "alphabeta" {
		t.Fatalf("reasoning() = %q; both field names must count", got)
	}
	if got := decoded.toolActivity(); got != 3 {
		t.Fatalf("toolActivity() = %d; each tool-part shape must count once", got)
	}
	if got := decoded.text(); got != "x" {
		t.Fatalf("text() = %q; a text part is still the answer", got)
	}
}

// The session snapshot serves a stub while a turn is in flight, so a working turn
// and a dead session look identical there. A provider frame is the difference, and
// a reader that ignores it refuses work that is arriving.
func TestLastAssistantWaitsWhileProviderFramesArrive(t *testing.T) {
	const idle = 120 * time.Millisecond
	started := time.Now()
	handler := server(t, func(int) string {
		if time.Since(started) > 3*idle {
			return `{"data":[{"id":"msg_done","type":"assistant","finish":"stop","text":"{\"version\":1}"}]}`
		}
		return `{"data":[{"id":"msg_work","type":"assistant","finish":"tool-calls","text":""}]}`
	})
	reader := &HTTP{URL: handler.URL, SessionID: "ses_fixture", IdleTimeout: idle, Poll: 5 * time.Millisecond,
		Activity: func(context.Context) time.Time { return time.Now() }}
	text, err := reader.LastAssistant(context.Background())
	if err != nil || string(text) != `{"version":1}` {
		t.Fatalf("frames did not keep the reader waiting: %q %v", text, err)
	}
	if elapsed := time.Since(started); elapsed < 2*idle {
		t.Fatalf("returned after %s, before the frames ran out", elapsed)
	}
}

// The same fixture without a fresh frame is refused at the window: the activity
// reader must be the reason the first test passes, not a wider window.
func TestLastAssistantRefusesWhenTheFramesStop(t *testing.T) {
	const idle = 120 * time.Millisecond
	handler := server(t, func(int) string {
		return `{"data":[{"id":"msg_work","type":"assistant","finish":"tool-calls","text":""}]}`
	})
	stale := time.Now().Add(-time.Hour)
	reader := &HTTP{URL: handler.URL, SessionID: "ses_fixture", IdleTimeout: idle, Poll: 5 * time.Millisecond,
		Activity: func(context.Context) time.Time { return stale }}
	started := time.Now()
	_, err := reader.LastAssistant(context.Background())
	if err == nil || !strings.Contains(err.Error(), "no provider frame") {
		t.Fatalf("a silent stream was accepted: %v", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("refusal took %s", elapsed)
	}
}

// The step that stopped on 2026-12-06 was not ambiguous. Its reply carried one
// well-formed answer object after one sentence of preamble, and the parser refused
// it because the prose was there at all — while a fenced block, the same kind of
// habit, was accepted. The verdict file was already on disk: 15 KB, thirteen
// findings, twelve of them Verified. The visit was spent anyway.
func TestExtractObjectToleratesAPreambleButRefusesTwoAnswers(t *testing.T) {
	answer := `{"version":1,"step":"plan-reviewed-2","evidence":[{"name":"plan-review.verdict","artifact":"plan-review.verdict.json"}]}`
	preamble := "Findings F1 through F9 and N1 through N5 are recorded; the verdict is below.\n\n"
	if object, err := ExtractObject([]byte(preamble + answer)); err != nil || string(object) != answer {
		t.Fatalf("a preamble refused a well-formed answer: %q %v", object, err)
	}
	if _, err := ExtractObject([]byte(preamble + answer + "\n" + answer)); err == nil {
		t.Fatal("two answers were accepted; the reply does not say which one is the step's")
	}
	if _, err := ExtractObject([]byte(preamble + answer[:40])); err == nil {
		t.Fatal("an unterminated answer was accepted")
	}
}

// The reply from plan-reviewed-3 was well-formed prose plus well-formed JSON except
// for one bracket: `"yoursToDecide":["a","b"}}`. The first version of the scanner
// reported "the reply contains 5 JSON objects", which would send the next reader
// hunting an ambiguity that does not exist. The refusal must name the malformed
// envelope and where it is — and must never accept one of its members instead.
func TestExtractObjectNamesABrokenEnvelopeRatherThanCountingItsMembers(t *testing.T) {
	reply := "The verdict is `request_changes` with routing `revise`. Writing the handoff now.\n\n" +
		`{"version":1,"step":"plan-reviewed-3","evidence":[{"name":"plan-review.verdict","artifact":"plan-review.verdict.json"}],"handoff":{"to":"planned","yoursToDecide":["a","b"}}`
	_, err := ExtractObject([]byte(reply))
	if err == nil {
		t.Fatal("a malformed envelope was accepted")
	}
	message := err.Error()
	if strings.Contains(message, "JSON objects") {
		t.Fatalf("the refusal counts the envelope's members as answers: %v", message)
	}
	if !strings.Contains(message, "does not parse") {
		t.Fatalf("the refusal does not name the malformed envelope: %v", message)
	}
	if _, err := ExtractObject([]byte(`{"version":1,"handoff":{"to":"planned"}`)); err == nil {
		t.Fatal("a member of an unclosed envelope was accepted as the answer")
	}
}

// An instance that publishes @liveness governs its own liveness. The message
// snapshot serves a stub while a turn is in flight — measured flat for four
// minutes, and eight in another case — so a working tool-argument write is
// invisible there, and a window measured from the snapshot kills it.
func TestLastAssistantObeysAWorkingDeclarationBeyondTheWindow(t *testing.T) {
	handler := server(t, func(int) string {
		return `{"data":[{"id":"msg_tool","type":"assistant","finish":"tool-calls","text":"working"}]}`
	})
	reader := &HTTP{
		URL: handler.URL, SessionID: "ses_fixture",
		IdleTimeout: 120 * time.Millisecond, Poll: 10 * time.Millisecond,
		Declaration: func(context.Context) (Declaration, bool) {
			return Declaration{Verdict: "working", Idle: time.Second}, true
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	if _, err := reader.LastAssistant(ctx); err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Fatalf("a working declaration was cut by the snapshot window: %v", err)
	}
}

// The refusal cites the record, so the next investigation starts from a sentence
// rather than from payload forensics.
func TestLastAssistantRefusesAStalledDeclarationWithItsEvidence(t *testing.T) {
	handler := server(t, func(int) string {
		return `{"data":[{"id":"msg_tool","type":"assistant","finish":"tool-calls","text":"working"}]}`
	})
	reader := &HTTP{
		URL: handler.URL, SessionID: "ses_fixture",
		IdleTimeout: 5 * time.Second, Poll: 10 * time.Millisecond,
		Declaration: func(context.Context) (Declaration, bool) {
			return Declaration{
				Verdict: "stalled", Idle: 20 * time.Minute, LastProgressAt: "2026-12-05T04:42:33Z",
				Evidence: "reasoning 10963 chars, content 0, toolArgs 5579, endedToolCalls 6, turns 0",
			}, true
		},
	}
	_, err := reader.LastAssistant(context.Background())
	if err == nil {
		t.Fatal("a stalled declaration was not refused")
	}
	for _, want := range []string{"declared stalled", "20m0s", "2026-12-05T04:42:33Z", "toolArgs 5579"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal %q does not name %q", err, want)
		}
	}
}

// A refused answer remains the session's newest turn until the agent answers the
// steer. Reading the newest turn again would return the refusal, so the re-ask
// waits for a different turn identity.
func TestNextAssistantWaitsForTheTurnAfterTheRefusal(t *testing.T) {
	var calls atomic.Int64
	handler := server(t, func(int) string {
		if calls.Add(1) < 4 {
			return `{"data":[{"id":"msg_refused","type":"assistant","finish":"stop","text":"prose without an object"}]}`
		}
		return `{"data":[{"id":"msg_answered","type":"assistant","finish":"stop","text":"{\"version\":1}"},` +
			`{"id":"msg_refused","type":"assistant","finish":"stop","text":"prose without an object"}]}`
	})
	reader := &HTTP{URL: handler.URL, SessionID: "ses_fixture", IdleTimeout: 2 * time.Second, Poll: 10 * time.Millisecond}
	first, err := reader.LastAssistantAnswer(context.Background())
	if err != nil || first.ID != "msg_refused" {
		t.Fatalf("first answer: %+v %v", first, err)
	}
	second, err := reader.NextAssistantAnswer(context.Background(), first.ID)
	if err != nil {
		t.Fatalf("next answer: %v", err)
	}
	if second.ID != "msg_answered" || string(second.Text) != `{"version":1}` {
		t.Fatalf("next answer = %+v", second)
	}
}

// A deliberate pause holds a live session indefinitely. The snapshot stays flat
// across the idle window while the agent is paused, so a reader that counted
// that window would abandon the step before resume.
func TestLastAssistantWaitsThroughAPausedDeclarationPastTheIdleWindow(t *testing.T) {
	const idle = 80 * time.Millisecond
	started := time.Now()
	handler := server(t, func(int) string {
		if time.Since(started) > 4*idle {
			return `{"data":[{"id":"msg_done","type":"assistant","finish":"stop","text":"{\"version\":1}"}]}`
		}
		return `{"data":[{"id":"msg_pause","type":"assistant","finish":"tool-calls","text":"working"}]}`
	})
	reader := &HTTP{
		URL: handler.URL, SessionID: "ses_fixture",
		IdleTimeout: idle, Poll: 10 * time.Millisecond,
		Declaration: func(context.Context) (Declaration, bool) {
			if time.Since(started) < 3*idle {
				return Declaration{Verdict: "paused", Idle: 0}, true
			}
			return Declaration{Verdict: "working", Idle: time.Second}, true
		},
	}
	text, err := reader.LastAssistant(context.Background())
	if err != nil || string(text) != `{"version":1}` {
		t.Fatalf("paused wait: %q %v", text, err)
	}
	if elapsed := time.Since(started); elapsed < 3*idle {
		t.Fatalf("returned after %s, before the pause elapsed", elapsed)
	}
}

// The hard cap bounds active work, not a deliberate pause: a plan paused for
// longer than its cap must still be alive when it resumes.
func TestLastAssistantExcludesPausedTimeFromTheHardCap(t *testing.T) {
	const idle = 10 * time.Second
	const cap = 150 * time.Millisecond
	started := time.Now()
	handler := server(t, func(int) string {
		if time.Since(started) > 350*time.Millisecond {
			return `{"data":[{"id":"msg_done","type":"assistant","finish":"stop","text":"{\"version\":1}"}]}`
		}
		return `{"data":[{"id":"msg_pause","type":"assistant","finish":"tool-calls","text":"working"}]}`
	})
	reader := &HTTP{
		URL: handler.URL, SessionID: "ses_fixture",
		IdleTimeout: idle, MaxDuration: cap, Poll: 10 * time.Millisecond,
		Declaration: func(context.Context) (Declaration, bool) {
			if time.Since(started) < 300*time.Millisecond {
				return Declaration{Verdict: "paused"}, true
			}
			return Declaration{Verdict: "working"}, true
		},
	}
	text, err := reader.LastAssistant(context.Background())
	if err != nil || string(text) != `{"version":1}` {
		t.Fatalf("paused hard-cap wait: %q %v", text, err)
	}
	if elapsed := time.Since(started); elapsed <= cap {
		t.Fatalf("returned after %s, too soon to prove the pause exceeded the cap", elapsed)
	}
}

// A semantic progress declaration ignores stream/snapshot activity: a provider
// still streaming prose cannot extend the actual-progress clock forever.
func TestLastAssistantEnforcesSemanticProgressNotStreamActivity(t *testing.T) {
	handler := server(t, func(call int) string {
		return `{"data":[{"id":"msg_live","type":"assistant","finish":"tool-calls","text":"` + strings.Repeat("x", call) + `"}]}`
	})
	progressAt := time.Now().Add(-time.Minute)
	reader := &HTTP{
		URL: handler.URL, SessionID: "ses_fixture", IdleTimeout: 100 * time.Millisecond, Poll: 10 * time.Millisecond,
		Declaration: func(context.Context) (Declaration, bool) {
			return Declaration{
				Verdict: "working", ProgressKnown: true, ProgressAt: progressAt,
				ProgressSeq: 3, LastProgressKind: "tool.completed", Evidence: "semantic fixture",
			}, true
		},
	}
	started := time.Now()
	_, err := reader.LastAssistant(context.Background())
	if err == nil || time.Since(started) > time.Second {
		t.Fatalf("semantic idle wait = %v after %s", err, time.Since(started))
	}
	reason, detail, ok := TimeoutReason(err)
	if !ok || reason != "idle-timeout" || !strings.Contains(detail, "semantic fixture") {
		t.Fatalf("timeout = %q %q %v (%v)", reason, detail, ok, err)
	}
}

// An open tool is allowed to execute inside its own budget even while the model
// stream is silent; once the budget is exceeded it is a structured idle timeout.
func TestLastAssistantBoundsOpenToolByToolTimeout(t *testing.T) {
	handler := server(t, func(int) string {
		return `{"data":[]}`
	})
	progressAt := time.Now().Add(-10 * time.Minute)
	started := time.Now()
	reader := &HTTP{
		URL: handler.URL, SessionID: "ses_fixture", IdleTimeout: 80 * time.Millisecond, Poll: 10 * time.Millisecond,
		Declaration: func(context.Context) (Declaration, bool) {
			return Declaration{
				Verdict: "working", ProgressKnown: true, ProgressAt: progressAt,
				OpenTool: "api_check_run_specs", OpenToolStartedAt: time.Now().Add(-10 * time.Second),
				ToolTimeout: 150 * time.Millisecond,
			}, true
		},
	}
	_, err := reader.LastAssistant(context.Background())
	reason, detail, ok := TimeoutReason(err)
	if !ok || reason != "idle-timeout" || !strings.Contains(detail, "api_check_run_specs") {
		t.Fatalf("tool timeout = %q %q %v (%v)", reason, detail, ok, err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("tool timeout took %s", elapsed)
	}
}

func TestLastAssistantHonoursWatchdogAndRouteDeadline(t *testing.T) {
	done := `{"data":[{"id":"msg_done","type":"assistant","finish":"stop","text":"{\"version\":1}"}]}`
	handler := server(t, func(int) string { return done })
	reader := &HTTP{
		URL: handler.URL, SessionID: "ses_fixture", IdleTimeout: time.Second, Poll: 10 * time.Millisecond,
		Deadline: time.Now().Add(-time.Second),
	}
	_, err := reader.LastAssistant(context.Background())
	if reason, _, ok := TimeoutReason(err); !ok || reason != "max-duration" {
		t.Fatalf("deadline error = %v (reason %q ok %v)", err, reason, ok)
	}
	reader.Deadline = time.Time{}
	reader.Declaration = func(context.Context) (Declaration, bool) {
		return Declaration{Verdict: "working", WatchdogReason: "idle-timeout", WatchdogDetail: "watchdog marker"}, true
	}
	_, err = reader.LastAssistant(context.Background())
	if reason, detail, ok := TimeoutReason(err); !ok || reason != "idle-timeout" || !strings.Contains(detail, "watchdog marker") {
		t.Fatalf("watchdog error = %v (reason %q detail %q ok %v)", err, reason, detail, ok)
	}
}
