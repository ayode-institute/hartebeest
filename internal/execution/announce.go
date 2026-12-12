// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// hookVersion is the envelope's schema version.
const hookVersion = 1

// HookEnvelope is what an announcement hook receives on stdin.
//
// It is provider-neutral on purpose: the address is a locator string and the
// provider a name, so an adapter for another tracker reads the same document and
// Hartebeest never learns what GitHub is.
type HookEnvelope struct {
	Version int       `json:"version"`
	Issue   HookIssue `json:"issue"`
	Run     string    `json:"run"`
	Visit   string    `json:"visit"`
	Edge    string    `json:"edge"`
	From    string    `json:"from"`
	To      string    `json:"to"`
	// Outcome is "completed" for a transition, and the stop's outcome otherwise.
	Outcome string `json:"outcome"`
	At      string `json:"at"`
	// IdempotencyKey names this transition, so a handler that must act at most
	// once can say so: <run>:<visit>:<edge>.
	IdempotencyKey string `json:"idempotencyKey"`
}

// HookIssue is the provider-neutral address of the issue a route addresses.
type HookIssue struct {
	Provider string `json:"provider"`
	Locator  string `json:"locator"`
}

// announce runs the configured hook for one transition. It is a side effect:
// the transition is already journaled, so a hook that fails, hangs or exits
// non-zero is recorded and reported, never allowed to undo the transition or
// stop the route.
func announce(program string, timeout time.Duration, runDir, issueRef, run, visit, edge, from, to, outcome string, now func() time.Time) {
	program = strings.TrimSpace(program)
	if program == "" {
		return
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	at := now().UTC()
	envelope := HookEnvelope{
		Version:        hookVersion,
		Issue:          HookIssue{Provider: "github", Locator: issueRef},
		Run:            run,
		Visit:          visit,
		Edge:           edge,
		From:           from,
		To:             to,
		Outcome:        outcome,
		At:             at.Format(time.RFC3339Nano),
		IdempotencyKey: fmt.Sprintf("%s:%s:%s", run, visit, edge),
	}
	body, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "hartebeest: hook envelope: %v\n", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	command := exec.CommandContext(ctx, program)
	command.Stdin = bytes.NewReader(body)
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	runErr := command.Run()
	// The hook's own record, beside the transition it announces: a reader can see
	// what was attempted without reading the hook's log elsewhere.
	logDir := filepath.Join(runDir, "hooks")
	_ = os.MkdirAll(logDir, 0o700)
	record := map[string]any{
		"at": at.Format(time.RFC3339Nano), "visit": visit, "edge": edge,
		"program": program, "envelope": envelope, "output": tailString(output.String(), 4000),
	}
	if runErr != nil {
		record["error"] = runErr.Error()
	}
	encoded, _ := json.MarshalIndent(record, "", "  ")
	_ = os.WriteFile(filepath.Join(logDir, visit+".json"), append(encoded, '\n'), 0o600)
	if runErr != nil {
		fmt.Fprintf(os.Stderr, "hartebeest: transition hook %s for %s failed: %v\n", program, edge, runErr)
	}
}

// AnnounceEnd announces a route that ended without delivering: a stop, or the
// machine's negative terminal. A board that marked the issue as being handled
// clears the mark on either, because neither is work in progress any more.
//
// It uses the same hook and the same envelope as a routed transition, so an
// adapter needs no second path: outcome says which ending it was, and the edge
// names it as <state>-><ending>.
func AnnounceEnd(options Options, outcome *Outcome, now func() time.Time) {
	if outcome == nil {
		return
	}
	ending, state := "", ""
	switch {
	case outcome.Stopped != "":
		ending, state = "stopped", outcome.Stopped
	case outcome.Terminal == "abandoned":
		ending, state = "abandoned", "abandoned"
	default:
		return
	}
	if now == nil {
		now = time.Now
	}
	visit := state
	for _, step := range outcome.Steps {
		if step.State == state && step.StepID != "" {
			visit = step.StepID
			break
		}
	}
	announce(options.HookProgram, options.HookTimeout, outcome.RunDir, outcome.IssueRef,
		filepath.Base(outcome.RunDir), visit, state+"->"+ending, state, ending, ending, now)
}

func tailString(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	return text[len(text)-limit:]
}
