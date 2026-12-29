// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ayode-institute/hartebeest/internal/route"
)

// LeaseChoiceBinding is the durable record of one span's chosen option in a
// named N-way choice set. The option name is opaque to Hartebeest.
type LeaseChoiceBinding struct {
	Choice string   `json:"choice"`
	Option string   `json:"option"`
	Span   string   `json:"span,omitempty"`
	Leases []string `json:"leases,omitempty"`
}

// leaseCandidate is one complete key set the executor may take atomically. A
// candidate never interleaves keys from different options of one choice set.
// bindings names the newly selected consumer-span options to persist on success.
type leaseCandidate struct {
	keys     []string
	bindings map[int]string
}

// leaseChoiceExposure is the generic environment view of a currently open
// chosen binding: the choice set maps to the selected option and its keys.
type leaseChoiceExposure struct {
	Option string                `json:"option"`
	Leases []string              `json:"leases"`
	All    []leaseChoiceExposure `json:"all,omitempty"`
}

// leaseChoicesState is the run-state file beside lease.json. The journal is
// authoritative; this file is the same binding written before the step starts.
type leaseChoicesState struct {
	V        int                  `json:"v"`
	TS       string               `json:"ts"`
	Issue    string               `json:"issue,omitempty"`
	Run      string               `json:"run,omitempty"`
	Bindings []LeaseChoiceBinding `json:"bindings"`
}

// bindChoice records a consumer span's selected option.
func (s *spanSchedule) bindChoice(index int, option string) {
	if s.bindings == nil {
		s.bindings = map[int]string{}
	}
	option = strings.TrimSpace(option)
	if option != "" {
		s.bindings[index] = option
	}
}

// applyBindings merges newly selected bindings into the schedule.
func (s *spanSchedule) applyBindings(bindings map[int]string) {
	for index, option := range bindings {
		s.bindChoice(index, option)
	}
}

// rootOption returns the selected option for a span's consumer root.
func (s *spanSchedule) rootOption(r *route.Route, index int) (string, bool) {
	root := r.SpanChoiceRoot(index)
	option, ok := s.bindings[root]
	return option, ok
}

// consumingRoots lists every non-reuse consuming span index for a choice set,
// in declaration order.
func consumingRoots(r *route.Route, choice string) []int {
	seen := map[int]bool{}
	var roots []int
	for index, span := range r.NodeLeases {
		if span.Choice != choice {
			continue
		}
		root := r.SpanChoiceRoot(index)
		if span.Reuse != "" {
			continue
		}
		if !seen[root] {
			seen[root] = true
			roots = append(roots, root)
		}
	}
	// Include a target root referenced only through reuse, if any.
	for index, span := range r.NodeLeases {
		if span.Choice != choice || span.Reuse == "" {
			continue
		}
		root := r.SpanChoiceRoot(index)
		if !seen[root] {
			seen[root] = true
			roots = append(roots, root)
		}
	}
	sort.Ints(roots)
	return roots
}

// optionReserved reports whether another consuming root already claims option.
func (s *spanSchedule) optionReserved(r *route.Route, choice string, root int, option string) bool {
	for _, other := range consumingRoots(r, choice) {
		if other == root {
			continue
		}
		if bound, ok := s.bindings[other]; ok && bound == option {
			return true
		}
		otherSpan := r.NodeLeases[other]
		if strings.TrimSpace(otherSpan.Option) == option {
			return true
		}
	}
	return false
}

// openChoiceRoots returns the unique consumer roots among open choice spans,
// ordered by declaration index.
func (s *spanSchedule) openChoiceRoots(r *route.Route) []int {
	seen := map[int]bool{}
	var roots []int
	for index, span := range r.NodeLeases {
		if index >= len(s.states) || s.states[index] != route.SpanOpen || span.Choice == "" {
			continue
		}
		root := r.SpanChoiceRoot(index)
		if !seen[root] {
			seen[root] = true
			roots = append(roots, root)
		}
	}
	sort.Ints(roots)
	return roots
}

// candidateLeases returns every complete key set the current open spans can
// take, one option per open choice span, never mixing options. Fixed-lease
// routes return a single candidate identical to their open-span key set.
func (s *spanSchedule) candidateLeases(r *route.Route) []leaseCandidate {
	openAny := false
	for index := range r.NodeLeases {
		if index < len(s.states) && s.states[index] == route.SpanOpen {
			openAny = true
			break
		}
	}
	if !openAny {
		return nil
	}
	roots := s.openChoiceRoots(r)
	possible := make(map[int][]string, len(roots))
	for _, root := range roots {
		rootSpan := r.NodeLeases[root]
		set, ok := r.LeaseChoiceSet(rootSpan.Choice)
		if !ok {
			continue
		}
		if bound, exists := s.bindings[root]; exists {
			possible[root] = []string{bound}
			continue
		}
		if option := strings.TrimSpace(rootSpan.Option); option != "" {
			possible[root] = []string{option}
			continue
		}
		var options []string
		for _, option := range set.Options {
			name := strings.TrimSpace(option.Name)
			if s.optionReserved(r, rootSpan.Choice, root, name) {
				continue
			}
			options = append(options, name)
		}
		possible[root] = options
	}

	var chosenSets []map[int]string
	chosen := map[int]string{}
	used := map[string]map[string]bool{}
	var walk func(position int)
	walk = func(position int) {
		if position == len(roots) {
			copyMap := make(map[int]string, len(chosen))
			for key, value := range chosen {
				copyMap[key] = value
			}
			chosenSets = append(chosenSets, copyMap)
			return
		}
		root := roots[position]
		choice := r.NodeLeases[root].Choice
		if used[choice] == nil {
			used[choice] = map[string]bool{}
		}
		for _, option := range possible[root] {
			if used[choice][option] {
				continue
			}
			used[choice][option] = true
			chosen[root] = option
			walk(position + 1)
			delete(chosen, root)
			delete(used[choice], option)
		}
	}
	walk(0)
	if len(roots) > 0 && len(chosenSets) == 0 {
		return nil
	}
	if len(roots) == 0 {
		chosenSets = []map[int]string{{}}
	}

	var candidates []leaseCandidate
	for _, assignments := range chosenSets {
		seenKeys := map[string]bool{}
		var keys []string
		add := func(values []string) {
			for _, value := range values {
				key := strings.TrimSpace(value)
				if key == "" || seenKeys[key] {
					continue
				}
				seenKeys[key] = true
				keys = append(keys, key)
			}
		}
		for index, span := range r.NodeLeases {
			if index >= len(s.states) || s.states[index] != route.SpanOpen {
				continue
			}
			if span.Choice == "" {
				add(span.Leases)
				continue
			}
			root := r.SpanChoiceRoot(index)
			option := assignments[root]
			if option == "" {
				if bound, ok := s.bindings[root]; ok {
					option = bound
				}
			}
			if option == "" {
				continue
			}
			add(r.SpanLeaseKeys(index, option))
		}
		newBindings := map[int]string{}
		for root, option := range assignments {
			if _, already := s.bindings[root]; already {
				continue
			}
			newBindings[root] = option
		}
		candidates = append(candidates, leaseCandidate{keys: keys, bindings: newBindings})
	}
	return candidates
}

// candidateKeyUnion is every key named by any candidate, in first-seen order.
func candidateKeyUnion(candidates []leaseCandidate) []string {
	seen := map[string]bool{}
	var keys []string
	for _, candidate := range candidates {
		for _, key := range candidate.keys {
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			keys = append(keys, key)
		}
	}
	return keys
}

// choiceBindings is the durable binding list for every consumer span bound so
// far, in span-index order.
func (s *spanSchedule) choiceBindings(r *route.Route) []LeaseChoiceBinding {
	if len(s.bindings) == 0 {
		return nil
	}
	indices := make([]int, 0, len(s.bindings))
	for index := range s.bindings {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	var bindings []LeaseChoiceBinding
	for _, index := range indices {
		if index < 0 || index >= len(r.NodeLeases) {
			continue
		}
		span := r.NodeLeases[index]
		if span.Choice == "" {
			continue
		}
		option := s.bindings[index]
		if option == "" {
			continue
		}
		bindings = append(bindings, LeaseChoiceBinding{
			Choice: span.Choice,
			Option: option,
			Span:   r.SpanID(index),
			Leases: r.SpanLeaseKeys(index, option),
		})
	}
	return bindings
}

// openCandidateBindings lists the bindings an open candidate would select,
// including the current bindings and the candidate's new assignments.
func (s *spanSchedule) openCandidateBindings(r *route.Route, candidate leaseCandidate) []LeaseChoiceBinding {
	seen := map[int]bool{}
	var bindings []LeaseChoiceBinding
	for _, root := range s.openChoiceRoots(r) {
		if seen[root] {
			continue
		}
		seen[root] = true
		option := candidate.bindings[root]
		if option == "" {
			if bound, ok := s.bindings[root]; ok {
				option = bound
			}
		}
		if option == "" {
			continue
		}
		span := r.NodeLeases[root]
		bindings = append(bindings, LeaseChoiceBinding{
			Choice: span.Choice,
			Option: option,
			Span:   r.SpanID(root),
			Leases: r.SpanLeaseKeys(root, option),
		})
	}
	return bindings
}

// restoreBindings restores durable bindings by stable span identity. Unknown
// spans or options are ignored: a replay of the same route always matches.
func (s *spanSchedule) restoreBindings(r *route.Route, list []LeaseChoiceBinding) {
	if len(list) == 0 {
		return
	}
	if s.bindings == nil {
		s.bindings = map[int]string{}
	}
	for _, binding := range list {
		choice := strings.TrimSpace(binding.Choice)
		option := strings.TrimSpace(binding.Option)
		if choice == "" || option == "" {
			continue
		}
		if _, ok := r.ChoiceOption(choice, option); !ok {
			continue
		}
		for index, span := range r.NodeLeases {
			if r.SpanID(index) != binding.Span {
				continue
			}
			if span.Choice != choice || span.Reuse != "" {
				continue
			}
			s.bindings[index] = option
			break
		}
	}
}

// restoreBindingsFromEntries replays the journal's lease rows in order and
// restores the latest bindings they carried.
func (s *spanSchedule) restoreBindingsFromEntries(r *route.Route, entries []Entry) bool {
	restored := false
	for _, entry := range entries {
		if len(entry.LeaseChoices) == 0 {
			continue
		}
		s.restoreBindings(r, entry.LeaseChoices)
		restored = true
	}
	return restored
}

// activeLeaseChoices exposes currently open chosen bindings as a generic map
// choice set -> {option, leases}. Multiple simultaneously open distinct options
// in one set carry the first option/leases and the full list under "all".
func (s *spanSchedule) activeLeaseChoices(r *route.Route) map[string]leaseChoiceExposure {
	byChoice := map[string][]leaseChoiceExposure{}
	order := []string{}
	for index, span := range r.NodeLeases {
		if index >= len(s.states) || s.states[index] != route.SpanOpen || span.Choice == "" {
			continue
		}
		option, ok := s.rootOption(r, index)
		if !ok {
			continue
		}
		keys := r.SpanLeaseKeys(index, option)
		if _, seenChoice := byChoice[span.Choice]; !seenChoice {
			order = append(order, span.Choice)
		}
		duplicate := false
		for _, existing := range byChoice[span.Choice] {
			if existing.Option == option {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		byChoice[span.Choice] = append(byChoice[span.Choice], leaseChoiceExposure{Option: option, Leases: keys})
	}
	if len(order) == 0 {
		return nil
	}
	out := make(map[string]leaseChoiceExposure, len(order))
	for _, choice := range order {
		exposures := byChoice[choice]
		if len(exposures) == 1 {
			out[choice] = exposures[0]
			continue
		}
		first := exposures[0]
		first.All = append([]leaseChoiceExposure(nil), exposures[1:]...)
		out[choice] = first
	}
	return out
}

func leaseChoicesPath(planning planningRecord) string {
	recordPath := leaseRecordPath(planning)
	if recordPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(recordPath), "lease-choices.json")
}

// writeLeaseChoicesState atomically records all bindings before a step starts.
func writeLeaseChoicesState(planning planningRecord, bindings []LeaseChoiceBinding, now func() time.Time) error {
	path := leaseChoicesPath(planning)
	if path == "" || len(bindings) == 0 {
		return nil
	}
	if now == nil {
		now = time.Now
	}
	state := leaseChoicesState{
		V: 1, TS: now().UTC().Format(time.RFC3339Nano),
		Issue: planning.IssueRef, Run: planning.RunID,
		Bindings: bindings,
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	leaseRecordMu.Lock()
	defer leaseRecordMu.Unlock()
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(directory, ".lease-choices-*.json")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	if _, err := file.Write(encoded); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

// readLeaseChoicesState reads the run-state binding file if present.
func readLeaseChoicesState(planning planningRecord) (*leaseChoicesState, error) {
	path := leaseChoicesPath(planning)
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var state leaseChoicesState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

// pendingCandidate describes one candidate in a lease-pending record.
func (s *spanSchedule) pendingCandidate(r *route.Route, candidate leaseCandidate, blockers []LeaseBlocker) LeasePendingCandidate {
	return LeasePendingCandidate{
		Keys:     append([]string(nil), candidate.keys...),
		Choices:  s.openCandidateBindings(r, candidate),
		Blockers: blockers,
	}
}

// flattenCandidateBlockers is every blocker reported by any candidate, deduped
// in first-seen order.
func flattenCandidateBlockers(candidates []LeasePendingCandidate) []LeaseBlocker {
	seen := map[string]bool{}
	var blockers []LeaseBlocker
	for _, candidate := range candidates {
		for _, blocker := range candidate.Blockers {
			key := blocker.Resource + "\x00" + blocker.LeaseID
			if seen[key] {
				continue
			}
			seen[key] = true
			blockers = append(blockers, blocker)
		}
	}
	return blockers
}

// leaseQueueSummary describes one candidate's queue ticket or waiters-ahead
// position, or the empty string when the candidate is waiting only on a lease.
func leaseQueueSummary(candidate LeasePendingCandidate) string {
	var parts []string
	if candidate.TicketID != "" {
		parts = append(parts, "queued ticket "+candidate.TicketID)
		if candidate.Position > 0 {
			parts = append(parts, fmt.Sprintf("position %d", candidate.Position))
		}
		if candidate.WaitersAhead > 0 {
			parts = append(parts, fmt.Sprintf("waiters ahead %d", candidate.WaitersAhead))
		}
		if candidate.TicketExpiresAt != "" {
			parts = append(parts, "expires "+candidate.TicketExpiresAt)
		}
	} else if candidate.WaitersAhead > 0 {
		parts = append(parts, fmt.Sprintf("waiting behind %d earlier queue ticket(s)", candidate.WaitersAhead))
	}
	return strings.Join(parts, ", ")
}

// leaseCandidateSummary combines blockers and queue state for one candidate.
func leaseCandidateSummary(candidate LeasePendingCandidate) string {
	blockers := leaseBlockerSummary(candidate.Blockers)
	queue := leaseQueueSummary(candidate)
	if queue == "" {
		return blockers
	}
	if len(candidate.Blockers) == 0 {
		return queue
	}
	return blockers + "; " + queue
}

// leaseCandidatesSummary states every candidate's keys and blockers. A fixed
// route with one candidate yields the same summary as leaseBlockerSummary when
// no queue ticket is involved.
func leaseCandidatesSummary(candidates []LeasePendingCandidate) string {
	if len(candidates) == 0 {
		return "the store reported no blocker"
	}
	if len(candidates) == 1 && len(candidates[0].Choices) == 0 {
		return leaseCandidateSummary(candidates[0])
	}
	parts := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		label := strings.Join(candidate.Keys, ",")
		if len(candidate.Choices) > 0 {
			var choices []string
			for _, choice := range candidate.Choices {
				choices = append(choices, choice.Choice+"="+choice.Option)
			}
			label = "[" + strings.Join(choices, ", ") + "] " + label
		}
		parts = append(parts, label+": "+leaseCandidateSummary(candidate))
	}
	return strings.Join(parts, "; ")
}
