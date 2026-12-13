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

// The step carries the store location and the enforced mode without the caller
// exporting them; the holder knows the mounted root, the store is fleet/.
func TestLeaseEnvironmentPublishesTheStoreAndTheMode(t *testing.T) {
	root := "/home/david-ben-yaakov/eland/registry"
	env := strings.Join(leaseEnvironment(root), "\n")
	for _, want := range []string{
		"SASSABY_ROOT=" + root,
		"KUDU_ROOT=" + root + "/fleet",
		"KUDU_LEASE_GATE=enforce",
	} {
		if !strings.Contains(env, want) {
			t.Fatalf("lease environment does not contain %q:\n%s", want, env)
		}
	}
	if got := leaseEnvironment("  "); len(got) != 0 {
		t.Fatalf("an empty root produced %v", got)
	}
}
