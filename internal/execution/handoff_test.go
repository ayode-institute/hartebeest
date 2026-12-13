// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The evidence list is the step's proof and is checked strictly. A handoff
// reference is advice to the next phase, so an unresolvable one is dropped rather
// than allowed to discard the step: a reviewer finished a complete review, cited its
// own instance directory, and lost forty minutes to it.
func TestAnUnreadableHandoffReferenceIsDroppedNotFatal(t *testing.T) {
	directory := t.TempDir()
	artifact := filepath.Join(directory, "verdict.json")
	if err := os.WriteFile(artifact, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	resolve := func(path string) (string, error) {
		absolute := path
		if !filepath.IsAbs(absolute) {
			absolute = filepath.Join(directory, absolute)
		}
		info, err := os.Stat(absolute)
		if err != nil || info.IsDir() {
			return "", os.ErrNotExist
		}
		return absolute, nil
	}
	raw := []byte(`{"to":"planned","for":"agent-planning","summary":"s",
	 "read":[{"artifact":"verdict.json","why":"the review"},{"artifact":"klipspringer","why":"a directory"}],
	 "doNotRead":[{"artifact":"missing.txt","why":"absent"}]}`)
	handoff, err := parseHandoff(raw, resolve)
	if err != nil {
		t.Fatalf("a directory reference refused the handoff: %v", err)
	}
	if len(handoff.Read) != 1 || handoff.Read[0].Artifact != artifact {
		t.Fatalf("read = %+v", handoff.Read)
	}
	if len(handoff.NotRead) != 0 {
		t.Fatalf("notRead = %+v", handoff.NotRead)
	}
	// The structural rules still hold.
	if _, err := parseHandoff([]byte(`{"to":"planned","for":"agent-planning","summary":"s","read":[{"artifact":"","why":"x"}]}`), resolve); err == nil {
		t.Fatal("an empty artifact reference was accepted")
	}
}

// The prompt promises characters, so the limit must be characters: a brief full
// of multi-byte punctuation inside the stated budget was refused for its byte
// length and cost a planning step.
func TestHandoffSummaryIsMeasuredInCharacters(t *testing.T) {
	resolve := func(string) (string, error) { return "", nil }
	wide := strings.Repeat("\u2014", maxHandoffSummary) // em dash: 3 bytes, 1 character
	raw := json.RawMessage(`{"to":"implemented","for":"implementer","summary":"` + wide + `"}`)
	if _, err := parseHandoff(raw, resolve); err != nil {
		t.Fatalf("a summary of %d characters was refused: %v", maxHandoffSummary, err)
	}
	over := strings.Repeat("\u2014", maxHandoffSummary+1)
	raw = json.RawMessage(`{"to":"implemented","for":"implementer","summary":"` + over + `"}`)
	if _, err := parseHandoff(raw, resolve); err == nil {
		t.Fatal("a summary over the character limit was accepted")
	}
}

// The entry limit is a character budget, and 512 of them. A 233-character
// yoursToDecide entry stopped a two-and-a-half-hour review (#4117) under the old
// 200 limit; the prompt has always promised characters, not bytes.
func TestHandoffEntryIsMeasuredInCharacters(t *testing.T) {
	resolve := func(string) (string, error) { return "", nil }
	entry := strings.Repeat("\u2014", maxHandoffEntryChars) // em dash: 3 bytes, 1 character
	raw := json.RawMessage(`{"to":"implemented","for":"implementer","summary":"s","yoursToDecide":["` + entry + `"]}`)
	if _, err := parseHandoff(raw, resolve); err != nil {
		t.Fatalf("an entry of %d characters was refused: %v", maxHandoffEntryChars, err)
	}
	over := strings.Repeat("\u2014", maxHandoffEntryChars+1)
	raw = json.RawMessage(`{"to":"implemented","for":"implementer","summary":"s","yoursToDecide":["` + over + `"]}`)
	if _, err := parseHandoff(raw, resolve); err == nil {
		t.Fatal("an entry over the character limit was accepted")
	}
	// The exact shape that stopped #4117: 233 characters, refused by the old 200.
	old := strings.Repeat("x", 233)
	raw = json.RawMessage(`{"to":"implemented","for":"implementer","summary":"s","yoursToDecide":["` + old + `"]}`)
	if _, err := parseHandoff(raw, resolve); err != nil {
		t.Fatalf("a 233-character entry was refused: %v", err)
	}
}
