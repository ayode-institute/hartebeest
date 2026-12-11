// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// decisionSummary states what a completed step decided, in one line, from the
// artifacts it produced. The journal records that a step completed; without this
// a reader asking "what did that review say?" has to open artifacts by hand —
// and an agent answering a chronology question from the journal alone cannot
// answer at all, which is how a reviewer blocked twice on a verdict that was on
// disk the whole time (#8341).
func decisionSummary(records []EvidenceRecord) string {
	for _, record := range records {
		if summary := summarize(record.Name, record.Artifact); summary != "" {
			return summary
		}
	}
	return ""
}

func summarize(name, artifact string) string {
	switch {
	case strings.HasSuffix(name, ".verdict"):
		document, ok := loadJSON(artifact)
		if !ok {
			return ""
		}
		verdict, _ := document["verdict"].(string)
		if verdict == "" {
			return ""
		}
		return fmt.Sprintf("verdict=%s%s", verdict, verdictFindingIDs(document["findings"]))
	case name == "findings.disposed":
		document, ok := loadJSON(artifact)
		if !ok {
			return ""
		}
		outcome, _ := document["outcome"].(string)
		if outcome == "" {
			return ""
		}
		dispositions := make([]string, 0, 4)
		if items, ok := document["findings"].([]any); ok {
			for _, item := range items {
				entry, _ := item.(map[string]any)
				id, _ := entry["id"].(string)
				disposition, _ := entry["disposition"].(string)
				if id != "" && disposition != "" {
					dispositions = append(dispositions, id+"="+disposition)
				}
			}
		}
		if len(dispositions) == 0 {
			return "outcome=" + outcome
		}
		return fmt.Sprintf("outcome=%s %s", outcome, strings.Join(dispositions, ","))
	case name == "change.checkpointed":
		checkpoint := field(artifact, "checkpoint")
		delivery := field(artifact, "delivery")
		parts := make([]string, 0, 2)
		if checkpoint != "" {
			parts = append(parts, "checkpoint="+short(checkpoint))
		}
		if delivery != "" {
			parts = append(parts, "delivery="+delivery)
		}
		return strings.Join(parts, " ")
	case name == "pull-request.opened":
		document, ok := loadJSON(artifact)
		if !ok {
			return ""
		}
		if opened, ok := document["opened"].(bool); ok {
			summary := fmt.Sprintf("opened=%t", opened)
			if reason, _ := document["reason"].(string); reason != "" && !opened {
				summary += " reason=" + short(reason)
			}
			return summary
		}
	}
	return ""
}

func loadJSON(path string) (map[string]any, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var document map[string]any
	if json.Unmarshal(raw, &document) != nil {
		return nil, false
	}
	return document, true
}

// field reads one scalar from an artifact that may be JSON or the block form the
// implementation packet writes (`key: value`), because both are accepted there.
func field(path, key string) string {
	if document, ok := loadJSON(path); ok {
		if value, _ := document[key].(string); value != "" {
			return value
		}
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if rest, found := strings.CutPrefix(trimmed, key+":"); found {
			return strings.TrimSpace(rest)
		}
	}
	return ""
}

func verdictFindingIDs(raw any) string {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return ""
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		entry, _ := item.(map[string]any)
		if id, _ := entry["id"].(string); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	return " findings=[" + strings.Join(ids, ",") + "]"
}

func short(value string) string {
	value = strings.TrimSpace(value)
	if len(value) <= 40 {
		return value
	}
	return value[:40] + "…"
}
