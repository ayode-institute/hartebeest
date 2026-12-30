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
	"strings"
	"sync"
	"time"

	"github.com/ayode-institute/hartebeest/internal/lease"
	"github.com/ayode-institute/kudu"
)

// Lease record states. A record always exists for a live route, so "no lease
// held" is a recorded fact and is different from "the writer recorded nothing".
const (
	LeaseStateNone    = "none"
	LeaseStatePending = "lease-pending"
	LeaseStateHeld    = "held"
)

// DefaultLeaseRetryInterval and DefaultLeasePendingTimeout are the launch
// defaults. A zero option takes them; a negative pending timeout disables the
// overdue marker. Crossing the pending timeout marks the wait overdue; it never
// stops the route, releases held keys, or cancels the queue ticket.
const (
	DefaultLeaseRetryInterval  = 10 * time.Second
	DefaultLeasePendingTimeout = 30 * time.Minute
	// maxLeaseRetryInterval bounds the exponential backoff so a long wait does
	// not grow without limit.
	maxLeaseRetryInterval = 5 * time.Minute
)

// LeaseBlocker is one held resource that prevents an acquisition. It is the
// reader's view of kudu.Blocker, without the fields a reader does not need.
type LeaseBlocker struct {
	Resource  string `json:"resource"`
	LeaseID   string `json:"leaseId"`
	Producer  string `json:"producer,omitempty"`
	Subject   string `json:"subject,omitempty"`
	Run       string `json:"run,omitempty"`
	Instance  string `json:"instance,omitempty"`
	ExpiresAt string `json:"expiresAt"`
	Fence     uint64 `json:"fence,omitempty"`
}

// LeasePendingCandidate is one complete candidate key set tried during a
// blocked acquisition: with its choice bindings and the store's blockers.
type LeasePendingCandidate struct {
	Keys            []string             `json:"keys"`
	Choices         []LeaseChoiceBinding `json:"choices,omitempty"`
	Blockers        []LeaseBlocker       `json:"blockers,omitempty"`
	TicketID        string               `json:"ticketId,omitempty"`
	Position        int                  `json:"position,omitempty"`
	WaitersAhead    int                  `json:"waitersAhead,omitempty"`
	TicketExpiresAt string               `json:"ticketExpiresAt,omitempty"`
}

// LeaseQueueTicket records one pending FIFO queue ticket for a pending key set.
type LeaseQueueTicket struct {
	Keys         []string             `json:"keys"`
	Choices      []LeaseChoiceBinding `json:"choices,omitempty"`
	TicketID     string               `json:"ticketId"`
	Position     int                  `json:"position,omitempty"`
	WaitersAhead int                  `json:"waitersAhead,omitempty"`
	ExpiresAt    string               `json:"expiresAt,omitempty"`
}

// LeasePending is the state a blocked acquisition records.
type LeasePending struct {
	Keys            []string                `json:"keys"`
	Blockers        []LeaseBlocker          `json:"blockers,omitempty"`
	Candidates      []LeasePendingCandidate `json:"candidates,omitempty"`
	Tickets         []LeaseQueueTicket      `json:"tickets,omitempty"`
	TicketID        string                  `json:"ticketId,omitempty"`
	Position        int                     `json:"position,omitempty"`
	WaitersAhead    int                     `json:"waitersAhead,omitempty"`
	TicketExpiresAt string                  `json:"ticketExpiresAt,omitempty"`
	Attempt         int                     `json:"attempt"`
	Since           string                  `json:"since,omitempty"`
	Deadline        string                  `json:"deadline,omitempty"`
	Overdue         bool                    `json:"overdue,omitempty"`
}

// LeaseRecord is the local snapshot at <stateDir>/lease.json. It is written
// atomically beside liveness.json and supervision.json, and every live route has
// one: state "none" is a recorded fact, not an absent file.
type LeaseRecord struct {
	V          int                  `json:"v"`
	TS         string               `json:"ts"`
	Issue      string               `json:"issue,omitempty"`
	Run        string               `json:"run"`
	Step       string               `json:"step,omitempty"`
	Instance   string               `json:"instance,omitempty"`
	State      string               `json:"state"`
	LeaseID    string               `json:"leaseId,omitempty"`
	Keys       []string             `json:"keys,omitempty"`
	Choices    []LeaseChoiceBinding `json:"choices,omitempty"`
	AcquiredAt string               `json:"acquiredAt,omitempty"`
	ExpiresAt  string               `json:"expiresAt,omitempty"`
	Pending    *LeasePending        `json:"pending,omitempty"`
}

// leaseRecordMu serialises snapshot replacement: the run loop writes on every
// step, retry and release, while the holder's renewer writes the new expiry.
var leaseRecordMu sync.Mutex

// leaseRecordPath is the snapshot path for a run. A planning receipt without a
// storage-v2 state directory records nothing: the writer did not record a lease,
// and a reader must say so rather than derive a path it was not given.
func leaseRecordPath(planning planningRecord) string {
	stateDir := strings.TrimSpace(planning.StateDir)
	if stateDir == "" && strings.TrimSpace(planning.IssueDir) != "" {
		stateDir = filepath.Join(planning.IssueDir, "state")
	}
	if stateDir == "" {
		return ""
	}
	return filepath.Join(stateDir, "lease.json")
}

// writeLeaseRecord replaces the snapshot atomically. A failure is reported to
// the caller; the run treats it as a warning, because the local journal remains
// authoritative and a missing lease record is honestly "not recorded".
func writeLeaseRecord(planning planningRecord, record LeaseRecord, now func() time.Time) error {
	path := leaseRecordPath(planning)
	if path == "" {
		return nil
	}
	if record.Run == "" {
		record.Run = planning.RunID
	}
	if record.Issue == "" {
		record.Issue = planning.IssueRef
	}
	record.V = 1
	if now == nil {
		now = time.Now
	}
	record.TS = now().UTC().Format(time.RFC3339Nano)
	encoded, err := json.Marshal(record)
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
	file, err := os.CreateTemp(directory, ".lease-*.json")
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

// readLeaseRecord reads a snapshot for status. A missing file is nil, not an
// error: the writer recorded nothing.
func readLeaseRecord(planning planningRecord) (*LeaseRecord, error) {
	path := leaseRecordPath(planning)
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
	var record LeaseRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &record, nil
}

// leaseBlockers converts the store's blockers into the reader's shape.
func leaseBlockers(blockers []kudu.Blocker) []LeaseBlocker {
	out := make([]LeaseBlocker, 0, len(blockers))
	for _, blocker := range blockers {
		out = append(out, LeaseBlocker{
			Resource:  blocker.Resource,
			LeaseID:   blocker.LeaseID,
			Producer:  blocker.Holder.Producer,
			Subject:   blocker.Holder.Subject,
			Run:       blocker.Holder.Run,
			Instance:  blocker.Holder.Instance,
			ExpiresAt: blocker.ExpiresAt.UTC().Format(time.RFC3339Nano),
			Fence:     blocker.Fence,
		})
	}
	return out
}

// withQueueWait attaches one queue ticket from a lease attempt to a pending
// candidate. An expansion blocked behind other waiters has no own ticket yet;
// it still records the waiters-ahead count.
func withQueueWait(candidate LeasePendingCandidate, wait *lease.Wait) LeasePendingCandidate {
	if wait == nil {
		return candidate
	}
	candidate.TicketID = wait.TicketID
	candidate.Position = wait.Position
	candidate.WaitersAhead = wait.WaitersAhead
	if !wait.ExpiresAt.IsZero() {
		candidate.TicketExpiresAt = wait.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	return candidate
}

// leaseQueueTickets returns the queue ticket records for every pending
// candidate that owns a ticket, preserving candidate order.
func leaseQueueTickets(candidates []LeasePendingCandidate) []LeaseQueueTicket {
	var tickets []LeaseQueueTicket
	for _, candidate := range candidates {
		if candidate.TicketID == "" {
			continue
		}
		tickets = append(tickets, LeaseQueueTicket{
			Keys:         append([]string(nil), candidate.Keys...),
			Choices:      append([]LeaseChoiceBinding(nil), candidate.Choices...),
			TicketID:     candidate.TicketID,
			Position:     candidate.Position,
			WaitersAhead: candidate.WaitersAhead,
			ExpiresAt:    candidate.TicketExpiresAt,
		})
	}
	return tickets
}

// firstQueueCandidate selects the earliest-positioned pending candidate ticket,
// or a candidate waiting behind earlier tickets when no own ticket exists yet
// (an expansion blocked by other waiters), for the top-level pending and
// suspension summary.
func firstQueueCandidate(candidates []LeasePendingCandidate) (LeasePendingCandidate, bool) {
	found := false
	var selected LeasePendingCandidate
	for _, candidate := range candidates {
		if candidate.TicketID == "" && candidate.WaitersAhead == 0 {
			continue
		}
		better := !found
		if found {
			switch {
			case candidate.TicketID != "" && selected.TicketID == "":
				better = true
			case candidate.TicketID == "" && selected.TicketID != "":
				better = false
			case candidate.TicketID != "" && candidate.Position > 0 && (selected.Position == 0 || candidate.Position < selected.Position):
				better = true
			}
		}
		if better {
			selected = candidate
			found = true
		}
	}
	return selected, found
}

// leaseBlockerSummary states why an acquisition is waiting. It names every
// blocker the store reported; a blocker list the store left empty is stated as
// unrecorded rather than replaced by an inferred holder.
func leaseBlockerSummary(blockers []LeaseBlocker) string {
	if len(blockers) == 0 {
		return "the store reported no blocker"
	}
	parts := make([]string, 0, len(blockers))
	for _, blocker := range blockers {
		who := blocker.Producer
		if who == "" {
			who = "another instance"
		}
		parts = append(parts, fmt.Sprintf("%s held by %s (lease %s, expires %s)",
			blocker.Resource, who, blocker.LeaseID, blocker.ExpiresAt))
	}
	return strings.Join(parts, "; ")
}

// leaseRetryDelay is the bounded exponential backoff. Attempt 1 is the first
// retry after the first denial, so it waits exactly the configured interval.
func leaseRetryDelay(base time.Duration, attempt int) time.Duration {
	if base <= 0 {
		base = DefaultLeaseRetryInterval
	}
	delay := base
	for index := 1; index < attempt && delay < maxLeaseRetryInterval; index++ {
		delay *= 2
	}
	if delay > maxLeaseRetryInterval {
		delay = maxLeaseRetryInterval
	}
	return delay
}

// heldLeaseRecord builds the snapshot the holder's observer publishes.
func heldLeaseRecord(snapshot lease.Snapshot, step, instance string) LeaseRecord {
	record := LeaseRecord{
		State:    LeaseStateHeld,
		Step:     step,
		Instance: instance,
		LeaseID:  snapshot.ID,
		Keys:     append([]string(nil), snapshot.Keys...),
	}
	if !snapshot.AcquiredAt.IsZero() {
		record.AcquiredAt = snapshot.AcquiredAt.UTC().Format(time.RFC3339Nano)
	}
	if !snapshot.ExpiresAt.IsZero() {
		record.ExpiresAt = snapshot.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	// An empty id is a release, and a shrink that dropped the last key ends the
	// hold too. Say so explicitly rather than writing a held record with nothing
	// held.
	if snapshot.ID == "" || len(snapshot.Keys) == 0 {
		record = LeaseRecord{State: LeaseStateNone, Step: step, Instance: instance}
	}
	return record
}

// appendLeaseRelease records the outcome of giving a lease back. A release is
// evidence about the hold, not a step of the walk: it is journaled with the id
// and keys so a reader can tell a confirmed release from a hold left to expire.
func appendLeaseRelease(journal *Journal, planning planningRecord, step, instance, leaseID string, keys []string, releaseErr error) {
	if journal == nil || leaseID == "" {
		return
	}
	suffix := ""
	if len(keys) > 0 {
		suffix = " keys=" + strings.Join(keys, ",")
	}
	reason := "released " + leaseID + suffix
	if releaseErr != nil {
		reason = fmt.Sprintf("release %s failed%s: %v", leaseID, suffix, releaseErr)
	}
	entry := Entry{
		RunID: planning.RunID, StepID: instance, State: step,
		Outcome: "lease-release", Reason: reason,
	}
	if err := journal.Append(entry); err != nil {
		fmt.Fprintf(os.Stderr, "hartebeest: journal lease release: %v\n", err)
	}
}
