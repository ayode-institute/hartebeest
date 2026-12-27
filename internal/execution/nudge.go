// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// The nudge is the enforcement half of the draft rule. The roles are told to
// refresh a draft every 10 tool calls or 3 turns; a rule the agent can decline
// is the rule that let a planning step run 4 h 32 m and write nothing. This
// watcher counts completed turns and, when too many pass without a new
// checkpoint, says so once — never mid-turn, so it cannot interrupt work that is
// producing output.
var (
	nudgeInterval = 60 * time.Second
	nudgeTurns    = 3
	nudgeLimit    = 3
	// nudgeSpacing is the least time between two nudges. The turn budget alone
	// spent all three inside three minutes on a fast-turning step — three turns per
	// minute is ordinary for a step making small tool calls — which left the rest of
	// the visit with no intervention available. The budget is for a step that has
	// genuinely stopped checkpointing, and a minute of fast turns is not that.
	nudgeSpacing = 2 * time.Minute
)

const nudgeText = "You have completed %d turns since your last checkpoint. Write the artifact you are " +
	"working on to your instance directory now, marked `stage: draft` with every unknown named, then " +
	"continue. A later attempt resumes from that file; without it an interruption loses everything."

// sessionClient is the slice of the OpenCode session API a nudge needs.
type sessionClient struct {
	URL       string
	SessionID string
	Password  string
	Client    *http.Client
}

func (c sessionClient) client() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (c sessionClient) request(ctx context.Context, method, path string, body any) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	endpoint := strings.TrimRight(c.URL, "/") + path
	request, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, err
	}
	request.SetBasicAuth("opencode", c.Password)
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.client().Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("session API answered %d", response.StatusCode)
	}
	return payload, nil
}

// turns counts the assistant turns that have finished. A turn in flight is not
// counted, so a nudge is only ever considered at a boundary the agent reached on
// its own.
func (c sessionClient) turns(ctx context.Context) (int, error) {
	payload, err := c.request(ctx, http.MethodGet, "/api/session/"+url.PathEscape(c.SessionID)+"/message?limit=64&order=desc&type=assistant", nil)
	if err != nil {
		return 0, err
	}
	var page struct {
		Data []struct {
			Finish *string `json:"finish"`
			Text   string  `json:"text"`
		} `json:"data"`
	}
	if err := json.Unmarshal(payload, &page); err != nil {
		return 0, err
	}
	count := 0
	for _, message := range page.Data {
		if message.Finish != nil && *message.Finish != "" {
			count++
		}
	}
	return count, nil
}

// steer delivers the nudge as a steer item: it is read before the agent's next
// model call, so it lands at the boundary the count observed.
func (c sessionClient) steer(ctx context.Context, text string) (string, error) {
	payload, err := c.request(ctx, http.MethodPost, "/api/session/"+url.PathEscape(c.SessionID)+"/prompt",
		map[string]any{"text": text, "delivery": "steer"})
	if err != nil {
		return "", err
	}
	var response struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(payload, &response); err != nil {
		return "", err
	}
	return response.Data.ID, nil
}

// progressCount is how many checkpoints this step has recorded. The journal is
// re-read because it is the one place every writer agrees on.
func progressCount(path, stepID string) int {
	journal, err := OpenJournalRead(path)
	if err != nil {
		return 0
	}
	count := 0
	for _, entry := range journal.Entries() {
		if entry.Outcome == "progress" && entry.StepID == stepID {
			count++
		}
	}
	return count
}

// watchNudge issues at most nudgeLimit checkpoint steers while a step runs, one
// turn-budget apart, and only when the step has recorded no new checkpoint since
// the last one. A deliberate pause suppresses the nudge: the agent is not
// failing to checkpoint, it is held. It returns a function that waits for the
// watcher to stop.
func watchNudge(ctx context.Context, journal *Journal, journalPath string, entry Entry, session sessionClient, paused func() bool) func() {
	done := make(chan struct{})
	stop := make(chan struct{})
	go func() {
		defer close(done)
		baseline, err := session.turns(ctx)
		if err != nil {
			return
		}
		checkpoints := progressCount(journalPath, entry.StepID)
		issued := 0
		lastIssued := time.Time{}
		timer := time.NewTicker(nudgeInterval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-timer.C:
				if paused != nil && paused() {
					continue
				}
				turns, err := session.turns(ctx)
				if err != nil {
					continue
				}
				current := progressCount(journalPath, entry.StepID)
				if current > checkpoints {
					checkpoints = current
					baseline = turns
					continue
				}
				if turns-baseline < nudgeTurns || issued >= nudgeLimit {
					continue
				}
				if !lastIssued.IsZero() && time.Since(lastIssued) < nudgeSpacing {
					continue
				}
				text := fmt.Sprintf(nudgeText, turns-baseline)
				inboxID, err := session.steer(ctx, text)
				if err != nil {
					continue
				}
				record := entry
				record.Outcome = "steer"
				record.Evidence = nil
				record.Artifacts = nil
				record.Handoff = nil
				record.Steer = &SteerRecord{
					SessionID: session.SessionID, InboxID: inboxID, Text: text, Nudge: true,
					TextDigest: digestOfText(text),
				}
				record.At = time.Now().UTC().Format(time.RFC3339Nano)
				if err := journal.Append(record); err != nil {
					continue
				}
				issued++
				lastIssued = time.Now()
				baseline = turns
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() { close(stop) })
		<-done
	}
}

func digestOfText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
