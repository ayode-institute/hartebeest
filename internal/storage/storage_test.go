// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package storage

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestDeriveSanitizesTheLeafProjectAndNamesTheIssueNumber(t *testing.T) {
	root := t.TempDir()
	layout, err := Derive(root, "ayode-institute/codermerlin.academy-backend", 4979)
	if err != nil {
		t.Fatal(err)
	}
	issueDir := filepath.Join(root, "codermerlin-academy-backend", "4979")
	if layout.IssueDir != issueDir || layout.Project != "codermerlin-academy-backend" {
		t.Fatalf("layout = %+v", layout)
	}
	paths := layout.Paths("20261208T000000Z-fixture")
	if paths.LogDir != filepath.Join(issueDir, "logs", "20261208T000000Z-fixture") ||
		paths.PlanDir != filepath.Join(issueDir, "plans", "20261208T000000Z-fixture") ||
		paths.EvidenceDir != filepath.Join(issueDir, "evidence", "20261208T000000Z-fixture") ||
		paths.StateDir != filepath.Join(issueDir, "state") {
		t.Fatalf("paths = %+v", paths)
	}
}

func TestDeriveRefusesARelativeRootOrAnInvalidIssue(t *testing.T) {
	if _, err := Derive("relative", "owner/project", 1); !errors.Is(err, ErrStorage) {
		t.Fatalf("relative root = %v", err)
	}
	if _, err := Derive(t.TempDir(), "owner/project", 0); !errors.Is(err, ErrStorage) {
		t.Fatalf("issue zero = %v", err)
	}
	if _, err := Derive(t.TempDir(), "owner/pro ject", 1); !errors.Is(err, ErrStorage) {
		t.Fatalf("unaddressable project = %v", err)
	}
}
