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

// A checkout-clean probe that cannot run git must say why. A refused route that
// reports only "exit status 128" hides the repository's own explanation from the
// route's permanent ledger.
func TestCheckoutCleanCarriesGitStderr(t *testing.T) {
	err := probeCheckoutClean(context.Background(), Env{Cwd: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("the probe discarded git's stderr: %v", err)
	}
}
