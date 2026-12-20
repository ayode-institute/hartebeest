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

	"github.com/ayode-institute/hartebeest/internal/announcement"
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

// announce runs the per-issue hook for one transition. It is a side effect: the
// transition is already journaled, so a hook that fails, hangs, exits non-zero
// or no longer matches its planned digest is recorded and reported, never
// allowed to undo the transition or stop the route.
//
// The legacy program and timeout are used only when the plan carried no
// announcement. New routes always run the hook the plan froze.
func announce(a *announcement.Announcement, legacyProgram string, legacyTimeout time.Duration, runDir, issueRef, run, visit, edge, from, to, outcome string, now func() time.Time) {
	provider := "github"
	locator := issueRef
	program := legacyProgram
	timeout := legacyTimeout
	if a != nil {
		provider = a.Provider
		locator = a.Locator
		program = a.Program
		if a.TimeoutSeconds > 0 {
			timeout = time.Duration(a.TimeoutSeconds) * time.Second
		}
	}
	program = strings.TrimSpace(program)
	if program == "" {
		return
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if strings.TrimSpace(provider) == "" {
		provider = "github"
	}
	if strings.TrimSpace(locator) == "" {
		locator = issueRef
	}
	at := now().UTC()
	envelope := HookEnvelope{
		Version:        hookVersion,
		Issue:          HookIssue{Provider: provider, Locator: locator},
		Run:            run,
		Visit:          visit,
		Edge:           edge,
		From:           from,
		To:             to,
		Outcome:        outcome,
		At:             at.Format(time.RFC3339Nano),
		IdempotencyKey: fmt.Sprintf("%s:%s:%s", run, visit, edge),
	}
	record := map[string]any{
		"at": at.Format(time.RFC3339Nano), "visit": visit, "edge": edge,
		"provider": provider, "locator": locator, "program": program, "envelope": envelope,
	}
	if a != nil {
		record["programSha256"] = a.ProgramSHA256
		if err := a.Verify(); err != nil {
			record["error"] = err.Error()
			writeHookRecord(runDir, visit, record)
			fmt.Fprintf(os.Stderr, "hartebeest: transition hook for %s refused: %v\n", edge, err)
			return
		}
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
	record["output"] = tailString(output.String(), 4000)
	if runErr != nil {
		record["error"] = runErr.Error()
	}
	writeHookRecord(runDir, visit, record)
	if runErr != nil {
		fmt.Fprintf(os.Stderr, "hartebeest: transition hook %s for %s failed: %v\n", program, edge, runErr)
	}
}

// writeHookRecord keeps the announcement attempt beside the transition it
// announces, so a reader can see the provider, locator, program and digest
// without opening the hook's own log elsewhere.
func writeHookRecord(runDir, visit string, record map[string]any) {
	logDir := filepath.Join(runDir, "hooks")
	_ = os.MkdirAll(logDir, 0o700)
	encoded, _ := json.MarshalIndent(record, "", "  ")
	_ = os.WriteFile(filepath.Join(logDir, visit+".json"), append(encoded, '\n'), 0o600)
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
	a := outcome.Announcement
	if a == nil {
		a = options.Announcement
	}
	announce(a, options.HookProgram, options.HookTimeout, outcome.RunDir, outcome.IssueRef,
		filepath.Base(outcome.RunDir), visit, state+"->"+ending, state, ending, ending, now)
}

func tailString(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	return text[len(text)-limit:]
}
