// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"path/filepath"
	"strings"
)

// leaseEnvironment publishes the lease store and the gate mode to every step,
// so the agent can run `kudu explain` and a step started outside a shell that
// exported the store still carries it. The holder knows the mounted root; the
// store is its reserved fleet/ container. Enforce is the fleet's decision, not
// a per-step one: a delivery that cannot present a lease should refuse, not
// silently proceed without one.
func leaseEnvironment(sassabyRoot string) []string {
	root := strings.TrimSpace(sassabyRoot)
	if root == "" {
		return nil
	}
	return []string{
		"SASSABY_ROOT=" + root,
		"KUDU_ROOT=" + filepath.Join(root, "fleet"),
		"KUDU_LEASE_GATE=enforce",
	}
}
