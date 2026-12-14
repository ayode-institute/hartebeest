// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"strings"
	"testing"
)

// A gated MCP server compares the request's issue and run against the lease it
// honours, so every step must carry the identities its lease was minted with.
func TestAttributionEnvironmentPublishesIssueAndRun(t *testing.T) {
	env := strings.Join(attributionEnvironment("ayode-institute/codermerlin.academy-backend#8123", "20261214T060402Z-effd7650df02ead9"), "\n")
	for _, want := range []string{
		"KLIP_ATTRIBUTION_ISSUE=ayode-institute/codermerlin.academy-backend#8123",
		"KLIP_ATTRIBUTION_RUN=20261214T060402Z-effd7650df02ead9",
	} {
		if !strings.Contains(env, want) {
			t.Fatalf("attribution environment does not contain %q:\n%s", want, env)
		}
	}
	if got := attributionEnvironment("", "run"); len(got) != 0 {
		t.Fatalf("an empty issue produced %v", got)
	}
	if got := attributionEnvironment("owner/repo#1", "  "); len(got) != 0 {
		t.Fatalf("an empty run produced %v", got)
	}
}
