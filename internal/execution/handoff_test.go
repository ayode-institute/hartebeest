// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"os"
	"path/filepath"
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
