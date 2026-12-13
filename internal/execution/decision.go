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
//
// entries is the journal the step is about to join. An implementation's
// evidence is read against the findings earlier reviews raised, because the
// machine has no disposition -> fixing edge: the visit whose evidence names a
// disposed finding is the fixer the reviewer asks after (#8341).
func decisionSummary(records []EvidenceRecord, entries []Entry) string {
	raised := reviewFindingIDs(entries)
	for _, record := range records {
		if summary := summarize(record.Name, record.Artifact, raised); summary != "" {
			return summary
		}
	}
	return ""
}

func summarize(name, artifact string, raised []string) string {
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
		parts := make([]string, 0, 3)
		if checkpoint != "" {
			parts = append(parts, "checkpoint="+short(checkpoint))
		}
		if delivery != "" {
			parts = append(parts, "delivery="+delivery)
		}
		if addressed := addressedFindingIDs(artifact, raised); len(addressed) > 0 {
			parts = append(parts, "addressed=["+strings.Join(addressed, ",")+"]")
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
	ids := jsonFindingIDs(raw)
	if len(ids) == 0 {
		return ""
	}
	return " findings=[" + strings.Join(ids, ",") + "]"
}

func jsonFindingIDs(raw any) []string {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return nil
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		entry, _ := item.(map[string]any)
		if id, _ := entry["id"].(string); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// reviewFindingIDs is every finding id a completed review on this journal
// named, in order and without duplicates. A later review may drop a finding an
// implementation addressed; the earlier id stays eligible, because the
// implementation's own evidence is what says it was addressed.
func reviewFindingIDs(entries []Entry) []string {
	seen := make(map[string]bool)
	ids := make([]string, 0, 4)
	for _, entry := range entries {
		if entry.Outcome != "completed" {
			continue
		}
		for _, id := range entryReviewFindingIDs(entry) {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// entryReviewFindingIDs answers from the recorded decision first; a journal
// written before the decision existed falls back to the verdict artifact it
// points at.
func entryReviewFindingIDs(entry Entry) []string {
	if ids := decisionFindingIDs(entry.Decision); len(ids) > 0 {
		return ids
	}
	for _, record := range entry.Evidence {
		if !strings.HasSuffix(record.Name, ".verdict") {
			continue
		}
		document, ok := loadJSON(record.Artifact)
		if !ok {
			return nil
		}
		return jsonFindingIDs(document["findings"])
	}
	return nil
}

// decisionFindingIDs reads the ids out of the recorded form
// `verdict=blocked findings=[F-1,F-2]`.
func decisionFindingIDs(decision string) []string {
	return decisionBracketIDs(decision, "findings=[")
}

// decisionAddressedIDs reads the ids out of the recorded form
// `checkpoint=… addressed=[F-1,F-2]`.
func decisionAddressedIDs(decision string) []string {
	return decisionBracketIDs(decision, "addressed=[")
}

func decisionBracketIDs(decision, prefix string) []string {
	_, rest, found := strings.Cut(decision, prefix)
	if !found {
		return nil
	}
	list, _, found := strings.Cut(rest, "]")
	if !found {
		return nil
	}
	ids := make([]string, 0, 4)
	for _, id := range strings.Split(list, ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// addressedFindingIDs names what the implementation says it addressed. The
// checkpoint may state it (`addressed: F-1,F-2` or `"addressed":["F-1"]`); a
// checkpoint that only names the finding in prose is read against the ids
// earlier reviews raised, so the #4117 checkpoint needs no new field. The match
// is a whole id: a checkpoint naming COORD-VER-1-4117 does not also claim
// VER-1-4117.
func addressedFindingIDs(artifact string, raised []string) []string {
	ids := declaredAddressedIDs(artifact)
	raw, err := os.ReadFile(artifact)
	if err != nil {
		return ids
	}
	text := string(raw)
	for _, id := range raised {
		if !containsID(ids, id) && namesID(text, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func declaredAddressedIDs(artifact string) []string {
	if document, ok := loadJSON(artifact); ok {
		ids := make([]string, 0, 4)
		switch value := document["addressed"].(type) {
		case string:
			return splitFindingIDs(value)
		case []any:
			for _, item := range value {
				if id, _ := item.(string); id != "" {
					ids = append(ids, id)
				}
			}
		}
		return ids
	}
	return splitFindingIDs(field(artifact, "addressed"))
}

func splitFindingIDs(value string) []string {
	value = strings.Trim(value, "[] ")
	if value == "" {
		return nil
	}
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	})
	ids := make([]string, 0, len(fields))
	for _, id := range fields {
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func namesID(text, id string) bool {
	if id == "" {
		return false
	}
	for offset := 0; offset < len(text); {
		index := strings.Index(text[offset:], id)
		if index < 0 {
			return false
		}
		start := offset + index
		end := start + len(id)
		before := start == 0 || !idByte(text[start-1])
		after := end == len(text) || !idByte(text[end])
		if before && after {
			return true
		}
		offset = start + 1
	}
	return false
}

func idByte(value byte) bool {
	switch {
	case value >= 'a' && value <= 'z', value >= 'A' && value <= 'Z', value >= '0' && value <= '9':
		return true
	}
	return value == '-' || value == '_'
}

func short(value string) string {
	value = strings.TrimSpace(value)
	if len(value) <= 40 {
		return value
	}
	return value[:40] + "…"
}
