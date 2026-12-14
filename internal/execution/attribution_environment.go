// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import "strings"

// attributionEnvironment publishes the two identities every MCP call must carry.
//
// Klipspringer maps these slots to request headers (X-Modelrouter-Issue and
// X-Modelrouter-Run), and a gated server compares them byte for byte against the
// lease it will honour. With no slots set, every gated call arrives with an
// empty attribution and the gate refuses it: #8123's delivery could not run
// `build_stacks` at all — "lease identity mismatch: subject … does not match
// X-Modelrouter-Issue \"\"" — although it held the lease, because the values
// existed only in the holder, never in the step's environment.
//
// The values are the ones the lease was minted with, so a step cannot present an
// identity its own lease does not hold.
func attributionEnvironment(issueRef, runID string) []string {
	issue := strings.TrimSpace(issueRef)
	run := strings.TrimSpace(runID)
	if issue == "" || run == "" {
		return nil
	}
	return []string{
		"KLIP_ATTRIBUTION_ISSUE=" + issue,
		"KLIP_ATTRIBUTION_RUN=" + run,
	}
}
