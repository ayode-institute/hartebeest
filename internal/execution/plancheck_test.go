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

	"github.com/ayode-institute/hartebeest/internal/machine"
)

func TestPlanCheckGateCompletedRowRejectsNonRegularChecker(t *testing.T) {
	for _, kind := range []string{"directory", "dangling-symlink", "truly-absent"} {
		t.Run(kind, func(t *testing.T) {
			cwd := t.TempDir()
			script := filepath.Join(cwd, "utility-scripts", "plan-check.sh")
			if err := os.MkdirAll(filepath.Dir(script), 0700); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "directory":
				if err := os.Mkdir(script, 0700); err != nil {
					t.Fatal(err)
				}
			case "dangling-symlink":
				if err := os.Symlink("missing-plan-check-target", script); err != nil {
					t.Fatal(err)
				}
			}
			edge := machine.Edge{Requires: []machine.Requirement{{Condition: "P-check", Check: "plan-check"}}}
			record, err := planCheckRecordForEdge(edge, cwd, t.TempDir())
			if kind == "truly-absent" {
				if record != nil || err != nil {
					t.Fatalf("true absence = %+v, %v; want nil, nil", record, err)
				}
				return
			}
			if record != nil || err == nil {
				t.Fatalf("present non-regular checker = %+v, %v; want a fail-closed error", record, err)
			}
		})
	}
}
