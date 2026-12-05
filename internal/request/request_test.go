// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package request

import (
	"testing"
)

func TestParseSplitsBackgroundFromFacts(t *testing.T) {
	data, err := Parse([]byte(`{"background":"the issue body","facts":"head, worktree, stack"}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if data.Background != "the issue body" || data.Facts != "head, worktree, stack" {
		t.Fatalf("data = %+v", data)
	}
}

// A plain-text request keeps working: it is all facts, and no phase is told to
// read a background it was never given.
func TestParseTreatsPlainTextAsFacts(t *testing.T) {
	data, err := Parse([]byte("issue #1, head abc, stack partition/x"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if data.Background != "" || data.Facts == "" {
		t.Fatalf("data = %+v", data)
	}
}

func TestParseRefusalArms(t *testing.T) {
	for name, raw := range map[string]string{
		"unknown member": `{"background":"b","extra":"x"}`,
		"trailing":       `{"facts":"f"}{}`,
		"string member":  `{"facts":5}`,
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	if data, err := Parse(nil); err != nil || !data.Empty() {
		t.Fatalf("empty request: %+v %v", data, err)
	}
}

// Content that is not a JSON object is a plain-text request, not a malformed
// one: a caller who never adopted the member form keeps working.
func TestParseTreatsNonObjectJSONAsFacts(t *testing.T) {
	data, err := Parse([]byte(`[1,2]`))
	if err != nil || data.Facts != "[1,2]" {
		t.Fatalf("data = %+v %v", data, err)
	}
}

func TestEmptyDetection(t *testing.T) {
	if !(Data{}).Empty() {
		t.Fatal("zero data is not empty")
	}
	if (Data{Facts: " "}).Empty() != true {
		t.Fatal("blank facts is not empty")
	}
	if (Data{Background: "b"}).Empty() {
		t.Fatal("background-only data is empty")
	}
}
