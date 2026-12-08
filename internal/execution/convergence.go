// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"encoding/json"
	"os"
	"sort"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

// convergenceRoute applies a state's declared convergence policy to the review
// that just completed. It returns the alternate state when a finding id appears
// in `after` consecutive reviews of this state, together with the repeated ids.
// A first review has no prior set and can never converge; a review whose prior
// artifact cannot be read is not guessed at, because a streak across a gap is
// not a streak.
func convergenceRoute(document *machine.Machine, stateName string, records []EvidenceRecord, entries []Entry) (string, []string) {
	state, ok := document.States[stateName]
	if !ok || state.Convergence == nil {
		return "", nil
	}
	policy := state.Convergence
	current, ok := findingIDs(records, policy)
	if !ok || len(current) == 0 {
		return "", nil
	}
	prior := make([][]string, 0, policy.After-1)
	for index := len(entries) - 1; index >= 0 && len(prior) < policy.After-1; index-- {
		entry := entries[index]
		if entry.Outcome != "completed" || entry.State != stateName {
			continue
		}
		path := evidenceArtifact(entry.Evidence, policy.Evidence)
		if path == "" {
			break
		}
		ids, err := readFindingIDs(path, policy)
		if err != nil {
			break
		}
		prior = append(prior, ids)
	}
	if len(prior) < policy.After-1 {
		return "", nil
	}
	var repeated []string
	for _, id := range current {
		streak := 1
		for _, set := range prior {
			if containsID(set, id) {
				streak++
				continue
			}
			break
		}
		if streak >= policy.After {
			repeated = append(repeated, id)
		}
	}
	if len(repeated) == 0 {
		return "", nil
	}
	sort.Strings(repeated)
	return policy.Route, repeated
}

func evidenceArtifact(records []EvidenceRecord, name string) string {
	for _, record := range records {
		if record.Name == name {
			return record.Artifact
		}
	}
	return ""
}

func findingIDs(records []EvidenceRecord, policy *machine.Convergence) ([]string, bool) {
	path := evidenceArtifact(records, policy.Evidence)
	if path == "" {
		return nil, false
	}
	ids, err := readFindingIDs(path, policy)
	if err != nil {
		return nil, false
	}
	return ids, true
}

func readFindingIDs(path string, policy *machine.Convergence) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, err
	}
	var findings []map[string]json.RawMessage
	if err := json.Unmarshal(document[policy.Findings], &findings); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(findings))
	for _, finding := range findings {
		var id string
		if json.Unmarshal(finding[policy.ID], &id) == nil && id != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func containsID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}
