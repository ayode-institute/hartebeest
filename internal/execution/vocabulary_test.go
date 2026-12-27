// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAntelopeSourceHasNoBackendVocabulary is a static sweep: generic antelope
// source and its doctests must not introduce backend-specific terms. The terms
// are assembled so this test does not match itself.
func TestAntelopeSourceHasNoBackendVocabulary(t *testing.T) {
	forbidden := []string{
		"bl" + "ue",
		"gre" + "en",
		"colo" + "ur",
		"col" + "or",
		"part" + "ition",
		"comple" + "ment",
	}
	roots := []string{"../route", "../execution", "../planner", "../lease"}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
				continue
			}
			body, err := os.ReadFile(filepath.Join(root, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			lower := strings.ToLower(string(body))
			for _, word := range forbidden {
				if strings.Contains(lower, word) {
					t.Errorf("%s/%s contains backend vocabulary %q", root, entry.Name(), word)
				}
			}
		}
	}
}
