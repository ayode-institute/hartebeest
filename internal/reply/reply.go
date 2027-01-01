// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package reply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrReply classifies a reply that could not be read or extracted.
var ErrReply = errors.New("reply refused")

// DefaultIdleTimeout bounds the wait for a completed assistant message. It is
// an inactivity budget, not a total-duration cap: a new assistant message
// restarts it.
const DefaultIdleTimeout = 20 * time.Minute

// maxReplyBytes bounds the message page and the raw reply before extraction.
//
// The page holds the last turns of a session, and a session that ran a suite
// carries the tool calls that started it: a review that ran the BVT once
// answered with a page of eight megabytes. The bound exists so a runaway session
// cannot exhaust memory, not to refuse a step's own record, so it is sized for
// the largest legitimate page — thirty-two turns of tool calls — rather than for
// an ordinary answer.
const maxReplyBytes = 16 << 20

// Source returns the final assistant message of one agent session.
// D4 option A is the production implementation; a test supplies its own.
type Source interface {
	LastAssistant(context.Context) ([]byte, error)
}

// HTTP reads the final assistant message through Klipspringer's
// authenticated OpenCode V2 endpoint (D4 option A).
type HTTP struct {
	URL         string
	SessionID   string
	Password    string
	IdleTimeout time.Duration
	// MaxDuration is an optional total cap. Zero means none: an agent that keeps
	// producing new completed turns is not cut off by elapsed time.
	MaxDuration time.Duration
	// Deadline is an optional wall-clock hard deadline for the whole route
	// attempt. Unlike MaxDuration it is absolute and is not extended by a
	// pause; reaching it refuses even a completed answer.
	Deadline time.Time
	Poll     time.Duration

	// Activity, when set, reports the newest moment the model was known to be
	// streaming from a source other than the message snapshot — the gateway's own
	// frame journal. The snapshot serves a stub while a turn is in flight, so
	// without this a working turn is indistinguishable from a dead session.
	Activity func(context.Context) time.Time

	// Declaration, when set, reports what the instance says about its own
	// liveness — the @liveness record it publishes. When such a record exists it
	// is authoritative: a working agent is never cut by a window measured from a
	// message snapshot that cannot see it, and a stalled one is refused with the
	// record's own counters. Without a record the window and the frame journal
	// govern, which is the behaviour that predates the record.
	Declaration func(context.Context) (Declaration, bool)

	// Client is optional; tests and callers with a bounded transport may set it.
	Client *http.Client
}

// Declaration is one instance's own statement about whether it is producing
// anything. Verdict is `working`, `paused`, `stalled` or `dead`; the rest is the
// evidence a refusal cites, so the next investigation begins from a sentence
// rather than from payload forensics. A paused instance is alive and deliberately
// held at a boundary: its wait is not cut by idle or wall-time budgets, and a
// dead process still reports dead.
type Declaration struct {
	Verdict        string
	Idle           time.Duration
	LastProgressAt string
	Evidence       string
	// Semantic actual-progress fields. When ProgressKnown is true the wait uses
	// ProgressAt (and an bounded open tool call) as the only progress clock;
	// stream deltas, liveness heartbeats and tool starts cannot extend it.
	ProgressKnown      bool
	ProgressAt         time.Time
	ProgressSeq        uint64
	LastProgressKind   string
	LastProgressDetail string
	OpenTool           string
	OpenToolStartedAt  time.Time
	ToolTimeout        time.Duration
	// WatchdogReason communicates a structured stop reason written by Eland's
	// route watchdog (idle-timeout or max-duration).
	WatchdogReason string
	WatchdogDetail string
}

// TimeoutError is a structured stop reason for semantic idle/tool timeout or a
// route max-duration deadline. The execution layer maps Reason onto the
// workflow suspension reason instead of collapsing it into a generic failure.
type TimeoutError struct {
	Reason string
	Detail string
}

func (e *TimeoutError) Error() string { return fmt.Sprintf("%s: %s", ErrReply, e.Detail) }
func (e *TimeoutError) Unwrap() error { return ErrReply }

// TimeoutReason extracts the structured reason from a reply error.
func TimeoutReason(err error) (reason, detail string, ok bool) {
	var timeout *TimeoutError
	if errors.As(err, &timeout) {
		return timeout.Reason, timeout.Detail, true
	}
	return "", "", false
}

func (d Declaration) describe() string {
	parts := []string{fmt.Sprintf("agent declared %s", d.Verdict)}
	if d.Idle > 0 {
		parts = append(parts, fmt.Sprintf("idle %s", d.Idle.Round(time.Second)))
	}
	if d.LastProgressAt != "" {
		parts = append(parts, fmt.Sprintf("since %s", d.LastProgressAt))
	}
	if d.Evidence != "" {
		parts = append(parts, d.Evidence)
	}
	return strings.Join(parts, " — ")
}

type fatalReplyError struct{ err error }

func (f fatalReplyError) Error() string { return f.err.Error() }
func (f fatalReplyError) Unwrap() error { return f.err }

type message struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Text   string `json:"text"`
	Finish string `json:"finish"`
	// Reasoning is the model's own thinking stream, in either field name a
	// provider uses. It is not the answer, but it IS work: a turn that is
	// thinking has not stalled, and a live review was refused at 20 minutes
	// while its newest turn carried reasoning and a null content.
	Reasoning        string `json:"reasoning"`
	ReasoningContent string `json:"reasoning_content"`
	Content          []struct {
		Type       string `json:"type"`
		Text       string `json:"text"`
		ToolCallID string `json:"toolCallId"`
		ToolName   string `json:"toolName"`
	} `json:"content"`
	Error json.RawMessage `json:"error"`
}

// errorDetail renders the runtime's error explanation for a refusal, bounded so a
// hostile or verbose payload cannot become the error message itself.
func errorDetail(raw json.RawMessage) string {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return ""
	}
	var payload struct {
		Message  string `json:"message"`
		Type     string `json:"type"`
		Response struct {
			Body string `json:"body"`
		} `json:"response"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	detail := payload.Message
	if detail == "" {
		detail = payload.Response.Body
	}
	if detail == "" {
		return ""
	}
	detail = strings.Join(strings.Fields(detail), " ")
	if len(detail) > 400 {
		detail = detail[:400] + "…"
	}
	if payload.Type != "" {
		return fmt.Sprintf(" (%s): %s", payload.Type, detail)
	}
	return ": " + detail
}

// reasoning is the turn's thinking, whichever field the provider filled.
func (m message) reasoning() string { return m.Reasoning + m.ReasoningContent }

// toolActivity counts the tool calls a turn has issued. A turn that is calling
// tools is working, even before any tool result arrives and before it finishes.
func (m message) toolActivity() int {
	count := 0
	for _, part := range m.Content {
		switch {
		case part.ToolCallID != "":
			count++
		case part.Type == "tool", part.Type == "tool-call", part.Type == "tool_use":
			count++
		}
	}
	return count
}

// text is the message's own text, or the text parts of its content.
func (m message) text() string {
	if strings.TrimSpace(m.Text) != "" {
		return m.Text
	}
	var builder strings.Builder
	for _, part := range m.Content {
		if part.Type == "text" {
			builder.WriteString(part.Text)
		}
	}
	return builder.String()
}

// Answer is one completed assistant turn: the text that answers the step and the
// identity the session gave it. The identity is what lets a caller ask for the
// turn after a refused one instead of reading the refusal again.
type Answer struct {
	Text []byte
	ID   string
}

// LastAssistant waits for the session's final assistant turn. A tool-call turn
// is progress, not an answer: the agent continues after its tools. Only the
// newest turn decides the result, and it must have finished with text — a
// truncated turn and an older, superseded turn are both refusals, never answers.
func (r *HTTP) LastAssistant(ctx context.Context) ([]byte, error) {
	answer, err := r.LastAssistantAnswer(ctx)
	return answer.Text, err
}

// LastAssistantAnswer is LastAssistant with the turn's identity, so a caller that
// refuses the answer can wait for the next turn rather than re-reading this one.
func (r *HTTP) LastAssistantAnswer(ctx context.Context) (Answer, error) {
	return r.wait(ctx, "")
}

// NextAssistantAnswer waits for a completed assistant turn whose identity is not
// since. After a steer the refused answer remains the session's newest turn until
// the agent answers; reading the newest turn again would refuse the same sentence,
// consume the hook's attempts and stop a session that was about to answer.
func (r *HTTP) NextAssistantAnswer(ctx context.Context, since string) (Answer, error) {
	return r.wait(ctx, since)
}

func (r *HTTP) wait(ctx context.Context, since string) (Answer, error) {
	if strings.TrimSpace(r.URL) == "" || strings.TrimSpace(r.SessionID) == "" {
		return Answer{}, fmt.Errorf("%w: no session to read", ErrReply)
	}
	idle := r.IdleTimeout
	if idle <= 0 {
		idle = DefaultIdleTimeout
	}
	poll := r.Poll
	if poll <= 0 {
		poll = 500 * time.Millisecond
	}
	client := r.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	started := time.Now()
	lastProgress := started
	signature := ""
	var pausedSince time.Time
	var pausedTotal time.Duration
	var lastErr error
	for {
		text, id, done, progress, err := r.read(ctx, client)
		now := time.Now()
		if progress != signature {
			signature = progress
			lastProgress = now
		}
		if r.Activity != nil {
			if at := r.Activity(ctx); at.After(lastProgress) {
				lastProgress = at
			}
		}
		paused := false
		semanticActive := false
		var semanticDeclaration Declaration
		if r.Declaration != nil {
			if declaration, exists := r.Declaration(ctx); exists {
				if declaration.WatchdogReason != "" {
					detail := strings.TrimSpace(declaration.WatchdogDetail)
					if detail == "" {
						detail = declaration.describe()
					}
					return Answer{}, &TimeoutError{Reason: declaration.WatchdogReason, Detail: detail}
				}
				if declaration.ProgressKnown {
					semanticActive = true
					semanticDeclaration = declaration
				}
				switch declaration.Verdict {
				case "working":
					if !declaration.ProgressKnown {
						// The instance says it is producing and exposes no semantic
						// progress clock. The snapshot's blind spot is not evidence
						// about it, so the window measures from now.
						lastProgress = now
					}
				case "paused":
					// A deliberate pause is alive and held at a boundary. Neither the
					// idle window nor the wall-time cap may advance while it lasts.
					paused = true
				case "stalled":
					return Answer{}, &TimeoutError{Reason: "idle-timeout", Detail: declaration.describe()}
				case "dead":
					return Answer{}, fmt.Errorf("%w: %s", ErrReply, declaration.describe())
				}
			}
		}
		if paused {
			if pausedSince.IsZero() {
				pausedSince = now
			}
		} else if !pausedSince.IsZero() {
			// Resuming restores the pre-pause idle baseline: the pause is
			// excluded from elapsed time rather than treated as progress.
			pausedFor := now.Sub(pausedSince)
			pausedTotal += pausedFor
			lastProgress = lastProgress.Add(pausedFor)
			if lastProgress.After(now) {
				lastProgress = now
			}
			pausedSince = time.Time{}
		}
		if !r.Deadline.IsZero() && !now.Before(r.Deadline) {
			return Answer{}, &TimeoutError{
				Reason: "max-duration",
				Detail: fmt.Sprintf("route max-duration deadline %s reached", r.Deadline.UTC().Format(time.RFC3339)),
			}
		}
		if done && (since == "" || id != since) {
			return Answer{Text: text, ID: id}, nil
		}
		var fatal fatalReplyError
		if err != nil {
			lastErr = err
			if errors.As(err, &fatal) {
				return Answer{}, err
			}
		}
		active := now.Sub(started) - pausedTotal
		if !pausedSince.IsZero() {
			active -= now.Sub(pausedSince)
		}
		if r.MaxDuration > 0 && active > r.MaxDuration && pausedSince.IsZero() {
			return Answer{}, fmt.Errorf("%w: no completed assistant turn within the %s hard cap", ErrReply, r.MaxDuration)
		}
		if pausedSince.IsZero() {
			if semanticActive {
				if reason, detail, stopped := semanticTimeout(now, semanticDeclaration, idle, pausedTotal); stopped {
					return Answer{}, &TimeoutError{Reason: reason, Detail: detail}
				}
			} else if now.Sub(lastProgress) > idle {
				if lastErr != nil {
					return Answer{}, fmt.Errorf("%w: %s: %v", ErrReply, r.stalledFor(idle), lastErr)
				}
				return Answer{}, fmt.Errorf("%w: %s", ErrReply, r.stalledFor(idle))
			}
		}
		select {
		case <-ctx.Done():
			return Answer{}, ctx.Err()
		case <-time.After(poll):
		}
	}
}

// semanticTimeout applies the actual-progress rule. An open tool is allowed to
// run while its own execution budget lasts; without one, silence is measured
// from the newest completed artifact/tool/turn event. Paused time is excluded.
func semanticTimeout(now time.Time, declaration Declaration, idle, pausedTotal time.Duration) (reason, detail string, stopped bool) {
	evidence := declaration.Evidence
	if evidence != "" {
		evidence = " — " + evidence
	}
	if declaration.OpenTool != "" && !declaration.OpenToolStartedAt.IsZero() {
		limit := declaration.ToolTimeout
		if limit <= 0 {
			limit = time.Hour
		}
		age := now.Sub(declaration.OpenToolStartedAt) - pausedTotal
		if age > limit {
			return "idle-timeout", fmt.Sprintf("tool call %q executed for %s without completing, exceeding its %s tool timeout%s",
				declaration.OpenTool, age.Round(time.Second), limit, evidence), true
		}
		return "", "", false
	}
	age := now.Sub(declaration.ProgressAt) - pausedTotal
	if age > idle {
		kind := declaration.LastProgressKind
		if kind == "" {
			kind = "unknown"
		}
		detail := fmt.Sprintf("no semantic progress for %s (last progress %s at %s, progressSeq %d)%s",
			age.Round(time.Second), kind, declaration.ProgressAt.UTC().Format(time.RFC3339), declaration.ProgressSeq, evidence)
		return "idle-timeout", detail, true
	}
	return "", "", false
}

// stalledFor names what the window measured, so a refusal that saw frames reads
// differently from one that saw nothing at all.
func (r *HTTP) stalledFor(idle time.Duration) string {
	if r.Activity != nil {
		return fmt.Sprintf("no completed assistant turn and no provider frame for %s", idle)
	}
	return fmt.Sprintf("no completed assistant turn for %s", idle)
}

// read returns the newest text-bearing, non-tool-call turn (if any), plus a
// progress signature that changes whenever the session produces a new turn or
// more streamed text.
func (r *HTTP) read(ctx context.Context, client *http.Client) ([]byte, string, bool, string, error) {
	endpoint := strings.TrimRight(r.URL, "/") + "/api/session/" + url.PathEscape(r.SessionID) + "/message?limit=32&order=desc&type=assistant"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", false, "", fatalReplyError{fmt.Errorf("%w: request: %v", ErrReply, err)}
	}
	request.SetBasicAuth("opencode", r.Password)
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return nil, "", false, "", fmt.Errorf("%w: transport: %v", ErrReply, err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return nil, "", false, "", fatalReplyError{fmt.Errorf("%w: session authentication refused (HTTP %d)", ErrReply, response.StatusCode)}
	}
	if response.StatusCode != http.StatusOK {
		return nil, "", false, "", fmt.Errorf("%w: message read failed (HTTP %d)", ErrReply, response.StatusCode)
	}
	if kind, _, err := mime.ParseMediaType(response.Header.Get("Content-Type")); err != nil || kind != "application/json" {
		return nil, "", false, "", fatalReplyError{fmt.Errorf("%w: message read answered with %q", ErrReply, response.Header.Get("Content-Type"))}
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxReplyBytes+1))
	if err != nil {
		return nil, "", false, "", fmt.Errorf("%w: message read: %v", ErrReply, err)
	}
	if len(body) > maxReplyBytes {
		return nil, "", false, "", fatalReplyError{fmt.Errorf("%w: message exceeds %d bytes", ErrReply, maxReplyBytes)}
	}
	var page struct {
		Data []message `json:"data"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, "", false, "", fatalReplyError{fmt.Errorf("%w: message shape: %v", ErrReply, err)}
	}
	if len(page.Data) > 32 {
		return nil, "", false, "", fatalReplyError{fmt.Errorf("%w: message page is %d turns; the limit is 32", ErrReply, len(page.Data))}
	}
	signature := "empty"
	if len(page.Data) == 0 {
		return nil, "", false, signature, nil
	}
	for _, candidate := range page.Data {
		if candidate.Type != "assistant" || !strings.HasPrefix(candidate.ID, "msg_") {
			return nil, "", false, "", fatalReplyError{fmt.Errorf("%w: a message is not a clean assistant turn", ErrReply)}
		}
	}
	// The answer is the newest turn, never an older one: a previous turn is
	// history, and reading it as the result would accept work the agent has
	// already moved past.
	newest := page.Data[0]
	// Progress is any observable work: text, reasoning, an issued tool call, or a
	// new turn. Measuring only content text made a long reasoning phase — routine
	// at a high effort setting — indistinguishable from a dead session.
	signature = fmt.Sprintf("%s|%s|%d|%d|%d|%d", newest.ID, newest.Finish,
		len(newest.text()), len(newest.reasoning()), newest.toolActivity(), len(page.Data))
	switch newest.Finish {
	case "", "tool-calls":
		// Still in progress: the agent continues after its tools.
		return nil, newest.ID, false, signature, nil
	case "stop":
		if strings.TrimSpace(newest.text()) == "" {
			return nil, "", false, "", fatalReplyError{fmt.Errorf("%w: the agent's final turn completed without text", ErrReply)}
		}
		return []byte(newest.text()), newest.ID, true, signature, nil
	case "length":
		return nil, "", false, "", fatalReplyError{fmt.Errorf("%w: the agent's turn was truncated at the model's output limit (finish=length); the step did not finish", ErrReply)}
	case "error":
		// The runtime carries the gateway's own explanation on the message. A
		// refusal that says only finish="error" sends the next reader digging
		// through gateway traces for a sentence that was already here.
		return nil, "", false, "", fatalReplyError{fmt.Errorf("%w: the agent's turn ended with an error%s", ErrReply, errorDetail(newest.Error))}
	default:
		return nil, "", false, "", fatalReplyError{fmt.Errorf("%w: the agent's newest turn ended with finish=%q, which is not a completed answer", ErrReply, newest.Finish)}
	}
}

// ExtractObject returns the one JSON object that answers the step.
//
// A reply is written by a model, and models habitually introduce an answer: a
// sentence of summary first, a fenced block, a closing remark. The contract asks
// for the object alone, and this used to refuse anything else "because a reply
// that needed trimming is not the contract" — a strictness that on 2026-12-06
// discarded a completed plan review: fifteen kilobytes of finished, verified work
// on disk, refused for one sentence of prose before a well-formed object. A
// preamble is a habit, not a second answer, and a fenced block was already
// tolerated for exactly that reason; refusing one while accepting the other was
// an inconsistency rather than a boundary.
//
// What is still refused is ambiguity — two parseable objects do not say which one
// answers the step — and a broken envelope. Both refusals must NAME what they
// found: the first version of this counted a malformed envelope's inner members as
// five separate answers, which sent the next reader hunting an ambiguity that did
// not exist when the actual defect was one missing bracket. A balanced span that
// does not parse, yet contains a parseable object inside it, is a container that
// failed to close a member — never a candidate answer, and never prose.
func ExtractObject(reply []byte) ([]byte, error) {
	if len(reply) == 0 {
		return nil, fmt.Errorf("%w: the reply is empty", ErrReply)
	}
	if len(reply) > maxReplyBytes {
		return nil, fmt.Errorf("%w: the reply is %d bytes; the limit is %d", ErrReply, len(reply), maxReplyBytes)
	}
	text := strings.TrimSpace(string(reply))
	if first := strings.IndexByte(text, '{'); first >= 0 {
		if closingBrace(text, first) < 0 {
			// The first object never closes. Whatever parses later is a member of
			// the envelope that failed, not an answer in its own right — and an
			// accepted member would be a reply the step never made.
			return nil, fmt.Errorf("%w: the reply's JSON object at byte %d is never closed", ErrReply, first)
		}
	}
	scanned := scanObjects(text)
	parsed := []span{}
	for _, candidate := range scanned {
		if candidate.err == nil {
			parsed = append(parsed, candidate)
		}
	}
	for _, broken := range scanned {
		if broken.err == nil {
			continue
		}
		for _, good := range parsed {
			if good.offset > broken.offset && good.offset < broken.offset+len(broken.text) {
				return nil, fmt.Errorf("%w: the reply's JSON object does not parse at byte %d (%v); a member inside it did parse, so this is one malformed envelope rather than several answers", ErrReply, broken.offset, broken.err)
			}
		}
	}
	switch len(parsed) {
	case 1:
		return []byte(parsed[0].text), nil
	case 0:
		if strings.ContainsRune(text, '{') {
			return nil, fmt.Errorf("%w: the reply contains an unterminated or malformed JSON object", ErrReply)
		}
		return nil, fmt.Errorf("%w: the reply contains no JSON object", ErrReply)
	default:
		offsets := []string{}
		for _, object := range parsed {
			offsets = append(offsets, fmt.Sprintf("%d", object.offset))
		}
		return nil, fmt.Errorf("%w: the reply contains %d JSON objects (at bytes %s), so it does not say which one answers the step", ErrReply, len(parsed), strings.Join(offsets, ", "))
	}
}

// span is a balanced brace region of the reply and what came of parsing it.
type span struct {
	text   string
	offset int
	err    error
}

// scanObjects returns every balanced brace region in the reply, in order, each
// with the result of parsing it. Scanning skips past a span it has taken, so an
// object's own members are never reported as spans of their own — unless the
// container itself failed to parse, which is exactly the case the caller must see.
func scanObjects(text string) []span {
	scanned := []span{}
	for index := 0; index < len(text); index++ {
		if text[index] != '{' {
			continue
		}
		end := closingBrace(text, index)
		if end < 0 {
			continue
		}
		region := text[index : end+1]
		var probe map[string]any
		err := json.Unmarshal([]byte(region), &probe)
		scanned = append(scanned, span{text: region, offset: index, err: err})
		if err == nil {
			index = end
			continue
		}
		// A container that failed to parse may be holding well-formed members, and
		// the caller has to see them to recognise a malformed envelope rather than
		// a serious answer. Keep scanning inside it.
	}
	return scanned
}

// closingBrace returns the index of the brace that closes the object opened at
// start, or -1 when it is never closed. Quoted strings are skipped, so a brace
// inside a string value does not change the depth.
func closingBrace(text string, start int) int {
	depth := 0
	inString := false
	escaped := false
	for position := start; position < len(text); position++ {
		character := text[position]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			switch character {
			case '\\':
				escaped = true
			case '"':
				inString = false
			}
			continue
		}
		switch character {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return position
			}
		}
	}
	return -1
}
