// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package router

import (
	"context"
	"strings"
	"testing"
)

// A delivery that did not open its PR must say why; the disposition decides on
// that reason, and an artifact without one leaves it guessing.
func TestDeliveryReasonRequiresAReasonWhenNothingOpened(t *testing.T) {
	dir := t.TempDir()
	silent := writeArtifact(t, dir, "pull-request.opened.json", `{"opened":false,"outcome":"blocked"}`)
	silent.Name = "pull-request.opened"
	err := probeDeliveryReason(context.Background(), Env{History: []Evidence{silent}})
	if err == nil || !strings.Contains(err.Error(), "must say why") {
		t.Fatalf("a silent refusal passed: %v", err)
	}

	spoken := writeArtifact(t, dir, "pull-request.opened.json", `{"opened":false,"outcome":"blocked","reason":"preconditions unmet"}`)
	spoken.Name = "pull-request.opened"
	if err := probeDeliveryReason(context.Background(), Env{History: []Evidence{spoken}}); err != nil {
		t.Fatalf("a refusal with a reason was refused: %v", err)
	}

	opened := writeArtifact(t, dir, "pull-request.opened.json", `{"opened":true,"pullRequest":8225}`)
	opened.Name = "pull-request.opened"
	if err := probeDeliveryReason(context.Background(), Env{History: []Evidence{opened}}); err != nil {
		t.Fatalf("an opened pull request was refused: %v", err)
	}
}

// The delivery role's own precondition tells it to name its BLOCKER, and #8123's
// artifact did exactly that — `blocker` plus a `blockers` array naming two real
// blockers — while this probe read only reason/blockedReason and suspended the
// route for giving no reason. A refusal that names its blocker has said why.
func TestDeliveryReasonAcceptsTheBlockersTheRoleAsksFor(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		body string
	}{
		{"blocker", `{"opened":false,"blocker":"precheck refused: shared git state"}`},
		{"blockers", `{"opened":false,"blockers":[{"code":"PRECHECK_PRIVATE_INODES_FAILED","detail":"64 findings"}]}`},
		{"blockedReason", `{"opened":false,"blockedReason":"build_stacks absent"}`},
	}
	for _, c := range cases {
		artifact := writeArtifact(t, dir, c.name+".json", c.body)
		artifact.Name = "pull-request.opened"
		if err := probeDeliveryReason(context.Background(), Env{History: []Evidence{artifact}}); err != nil {
			t.Fatalf("%s: a refusal naming %s was refused: %v", c.name, c.name, err)
		}
	}

	empty := writeArtifact(t, dir, "empty.json", `{"opened":false,"blockers":[],"blocker":"  "}`)
	empty.Name = "pull-request.opened"
	if err := probeDeliveryReason(context.Background(), Env{History: []Evidence{empty}}); err == nil {
		t.Fatal("an empty blockers list and a blank blocker passed as a reason")
	}
}

func TestDeliveryValueProbesAreExactAndComplementary(t *testing.T) {
	tests := []struct {
		name     string
		probe    Probe
		admitted string
		refused  string
	}{
		{name: "code", probe: probeDeliveryCode, admitted: "code", refused: "none"},
		{name: "none", probe: probeDeliveryNone, admitted: "none", refused: "code"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cases := []struct {
				name     string
				document string
				history  bool
				admits   bool
			}{
				{name: "admitted value", document: `{"delivery":"` + test.admitted + `"}`, history: true, admits: true},
				{name: "other value", document: `{"delivery":"` + test.refused + `"}`, history: true},
				{name: "empty value", document: `{"delivery":""}`, history: true},
				{name: "padded value", document: `{"delivery":" ` + test.admitted + ` "}`, history: true},
				{name: "non-string value", document: `{"delivery":true}`, history: true},
				{name: "absent field", document: `{}`, history: true},
				{name: "absent document", history: false},
			}
			for _, testCase := range cases {
				t.Run(testCase.name, func(t *testing.T) {
					var history []Evidence
					if testCase.history {
						history = []Evidence{writeArtifact(t, t.TempDir(), "change.checkpointed.json", testCase.document)}
					}
					err := test.probe(context.Background(), Env{History: history})
					if testCase.admits {
						if err != nil {
							t.Fatalf("admitted value was refused: %v", err)
						}
						return
					}
					if err == nil {
						t.Fatal("refused value passed")
					}
					if !strings.Contains(err.Error(), "change.checkpointed.delivery") {
						t.Fatalf("refusal does not name the delivery field: %v", err)
					}
				})
			}
		})
	}
}

// "delivery: none" is a claim that nothing is to be handed over. A checkpoint
// that names a branch, a checkpoint commit or a changed path contradicts itself,
// and the archived edge must refuse the contradiction rather than trust the
// declaration over the evidence beside it.
func TestDeliveryEvidenceRefusesNoneWithWorkInIt(t *testing.T) {
	dir := t.TempDir()
	honest := writeArtifact(t, dir, "change.checkpointed.json",
		`{"version":1,"stage":"implemented","delivery":"none","changedPaths":[]}`)
	honest.Name = "change.checkpointed"
	if err := probeDeliveryEvidence(context.Background(), Env{History: []Evidence{honest}}); err != nil {
		t.Fatalf("a change with nothing to deliver was refused: %v", err)
	}

	code := writeArtifact(t, dir, "change.checkpointed.json",
		`{"version":1,"stage":"implemented","delivery":"code","branch":"issue-1-x","checkpoint":"0649365","changedPaths":["a.go"]}`)
	code.Name = "change.checkpointed"
	if err := probeDeliveryEvidence(context.Background(), Env{History: []Evidence{code}}); err != nil {
		t.Fatalf("a code delivery was refused: %v", err)
	}

	contradiction := writeArtifact(t, dir, "change.checkpointed.json",
		`{"version":1,"stage":"implemented","delivery":"none","branch":"issue-8334-condition-approve-edge","checkpoint":"0649365512cd530cdc1a748cd71eb004f8ffad29","changedPaths":["agents/state-machine.json"]}`)
	contradiction.Name = "change.checkpointed"
	err := probeDeliveryEvidence(context.Background(), Env{History: []Evidence{contradiction}})
	if err == nil {
		t.Fatal("delivery none with a branch, a commit and a changed path passed")
	}
	for _, want := range []string{"branch", "checkpoint", "changed path"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal does not name %q: %v", want, err)
		}
	}
}
