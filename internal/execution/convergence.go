// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"bytes"
	"encoding/json"
	"os"
	"sort"
	"strings"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

// convergenceRoute applies a state's declared convergence policy to the review
// that just completed. It returns the alternate state when a finding identity
// appears in `after` consecutive reviews of this state, together with the
// repeated identities. A first review has no prior set and can never converge; a
// review whose prior artifact cannot be read is not guessed at, because a streak
// across a gap is not a streak.
//
// A finding's identity is the id member named by the policy, or when the policy
// declares a fingerprint, the canonical JSON tuple of the member values it names.
// The latter lets a machine recognise the same finding across reviews that mint a
// fresh per-review id.
func convergenceRoute(document *machine.Machine, stateName string, records []EvidenceRecord, entries []Entry) (string, []string) {
	state, ok := document.States[stateName]
	if !ok || state.Convergence == nil {
		return "", nil
	}
	policy := state.Convergence
	current, ok := findingIdentities(records, policy)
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
		ids, err := readFindingIdentities(path, policy)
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

func findingIdentities(records []EvidenceRecord, policy *machine.Convergence) ([]string, bool) {
	path := evidenceArtifact(records, policy.Evidence)
	if path == "" {
		return nil, false
	}
	ids, err := readFindingIdentities(path, policy)
	if err != nil {
		return nil, false
	}
	return ids, true
}

func readFindingIdentities(path string, policy *machine.Convergence) ([]string, error) {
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
		if id, ok := findingIdentity(finding, policy); ok {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// findingIdentity returns one finding's stable identity under the policy, or
// false when the finding does not carry the identity it names. Strings are
// trimmed only for the emptiness check; the canonical JSON value decides the
// match, so formatting and object member order cannot split one identity in two.
func findingIdentity(finding map[string]json.RawMessage, policy *machine.Convergence) (string, bool) {
	if len(policy.Fingerprint) > 0 {
		values := make([]any, 0, len(policy.Fingerprint))
		for _, member := range policy.Fingerprint {
			raw, ok := finding[member]
			if !ok {
				return "", false
			}
			var value any
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if err := decoder.Decode(&value); err != nil {
				return "", false
			}
			if value == nil {
				return "", false
			}
			if text, ok := value.(string); ok && strings.TrimSpace(text) == "" {
				return "", false
			}
			values = append(values, value)
		}
		canonical, err := json.Marshal(values)
		if err != nil {
			return "", false
		}
		return string(canonical), true
	}
	var id string
	if err := json.Unmarshal(finding[policy.ID], &id); err != nil || id == "" {
		return "", false
	}
	return id, true
}

func containsID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}
