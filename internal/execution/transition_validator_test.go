// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"strings"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

// The judgement contract: version 1, one of two words, and an instruction only when
// instructing. A judge whose answer cannot be read is a refusal, never a pass.
func TestTheTransitionValidatorAnswerIsOneOfTwoWords(t *testing.T) {
	pass, err := parseTransitionValidatorDecision([]byte(`{"v":1,"decision":"pass","reason":"meets the requirement"}`))
	if err != nil || pass.Decision != transitionValidatorPass {
		t.Fatalf("pass: %+v %v", pass, err)
	}
	instruct, err := parseTransitionValidatorDecision([]byte(`{"v":1,"decision":"instruct","reason":"no finding count","instruction":"state the count"}`))
	if err != nil || instruct.Instruction != "state the count" {
		t.Fatalf("instruct: %+v %v", instruct, err)
	}
	// A fenced or introduced answer is tolerated the same way the reply envelope
	// tolerates one, because the judge is a model and models introduce answers.
	prose, err := parseTransitionValidatorDecision([]byte("Here is my decision.\n{\"v\":1,\"decision\":\"pass\",\"reason\":\"ok\"}\n"))
	if err != nil || prose.Decision != transitionValidatorPass {
		t.Fatalf("introduced answer: %+v %v", prose, err)
	}
	for name, raw := range map[string]string{
		"unreadable":     `not json at all`,
		"no instruction": `{"v":1,"decision":"instruct","reason":"something"}`,
		"third option":   `{"v":1,"decision":"revise","reason":"x"}`,
		"wrong version":  `{"v":2,"decision":"pass","reason":"x"}`,
		"empty":          ``,
	} {
		if _, err := parseTransitionValidatorDecision([]byte(raw)); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
}

// The prompt carries the state's requirement, the answer, and — on a re-ask — the
// instruction the node is answering, and states the two options it may choose between.
func TestTheTransitionValidatorPromptStatesTheTwoOptionsAndTheRequirement(t *testing.T) {
	prompt := transitionValidatorPrompt("plan-reviewed-9", "plan-reviewed", "agent-plan-reviewer",
		machine.State{Exit: []string{"plan-review.verdict"}},
		[]byte(`{"version":1}`), nil, nil)
	for _, want := range []string{"pass      —", "instruct  —", "plan-review.verdict", `{"version":1}`, "Prefer pass"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the prompt does not carry %q", want)
		}
	}
	reask := transitionValidatorPrompt("s", "st", "a", machine.State{}, []byte(`{}`), errRefusal{}, nil)
	if !strings.Contains(reask, "The instruction this answer was answering") {
		t.Fatal("a re-ask prompt does not name the instruction being answered")
	}
}

type errRefusal struct{}

func (errRefusal) Error() string { return "your reply was refused: missing handoff" }
