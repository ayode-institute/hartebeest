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
