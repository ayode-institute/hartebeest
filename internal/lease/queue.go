// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package lease

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ayode-institute/kudu"
)

// Wait describes a queued acquisition ticket owned by this holder.
type Wait struct {
	TicketID     string
	Keys         []string
	Position     int
	WaitersAhead int
	ExpiresAt    time.Time
	Blockers     []kudu.Blocker
}

// Attempt is one acquisition step: LeaseID is set when the holder has the
// lease, Wait is set when the request is still waiting for another holder or an
// earlier queue ticket.
type Attempt struct {
	LeaseID string
	Wait    *Wait
}

type queueTicket struct {
	id        string
	token     string
	keys      []string
	position  int
	expiresAt time.Time
}

func ticketKey(keys []string) string {
	return strings.Join(keys, "\x00")
}

// EnsureQueued takes the lease for keys, or enters Kudu's FIFO queue when the
// keys are held or an earlier waiter overlaps them. The first call tries a
// direct acquisition; a denial or queue-required refusal enqueues a ticket and
// returns the pending wait. Later calls claim the same ticket until it grants,
// renewing the ticket's wait TTL when needed.
func (h *Holder) EnsureQueued(ctx context.Context, keys []string, holder kudu.HolderInput, purpose string) (Attempt, error) {
	return h.ensureQueued(ctx, keys, holder, purpose, false)
}

// EnsureExpandingQueued is EnsureQueued for a lease-span walk. When the holder
// already has a lease, it tries to expand it atomically; a denied or
// queue-governed expansion returns a pending wait without releasing the keys the
// route still needs.
func (h *Holder) EnsureExpandingQueued(ctx context.Context, keys []string, holder kudu.HolderInput, purpose string) (Attempt, error) {
	return h.ensureQueued(ctx, keys, holder, purpose, true)
}

func (h *Holder) ensureQueued(ctx context.Context, keys []string, holder kudu.HolderInput, purpose string, expand bool) (Attempt, error) {
	normalized, err := normalize(keys)
	if err != nil {
		return Attempt{}, err
	}
	lostTickets := 0
	for {
		h.mu.Lock()
		if h.lost != nil {
			lost := h.lost
			h.mu.Unlock()
			return Attempt{}, lost
		}
		if h.id != "" {
			id, token := h.id, h.token
			held := append([]string(nil), h.keys...)
			missing := outside(normalized, held)
			h.mu.Unlock()
			if len(missing) == 0 {
				return Attempt{LeaseID: id}, nil
			}
			if !expand {
				return Attempt{}, fmt.Errorf("%w: %s not in the held set %v", ErrWidens, strings.Join(missing, ", "), held)
			}
			expanded, expandErr := h.client.Expand(ctx, kudu.ExpandRequest{LeaseID: id, Token: token, Resources: missing})
			if expandErr == nil {
				h.mu.Lock()
				if h.id == id {
					h.keys = unionKeys(h.keys, grantNames(expanded.Lease.Resources))
					if !expanded.Lease.ExpiresAt.IsZero() {
						h.expiresAt = expanded.Lease.ExpiresAt
					}
				}
				h.mu.Unlock()
				h.notify()
				return Attempt{LeaseID: id}, nil
			}
			var denied *kudu.DeniedError
			if errors.As(expandErr, &denied) {
				return Attempt{Wait: &Wait{Keys: append([]string(nil), missing...), Blockers: denied.Blockers}}, nil
			}
			var queueErr *kudu.QueueRequiredError
			if errors.As(expandErr, &queueErr) {
				return Attempt{Wait: &Wait{Keys: append([]string(nil), missing...), WaitersAhead: len(queueErr.Waiters)}}, nil
			}
			return Attempt{}, fmt.Errorf("lease: expand %v: %w", missing, expandErr)
		}
		h.mu.Unlock()

		key := ticketKey(normalized)
		h.mu.Lock()
		ticket := h.tickets[key]
		h.mu.Unlock()
		if ticket != nil {
			attempt, lost, claimErr := h.claimTicket(ctx, key, ticket)
			if claimErr != nil {
				return Attempt{}, claimErr
			}
			if !lost {
				return attempt, nil
			}
			lostTickets++
			if lostTickets > 1 {
				return Attempt{}, fmt.Errorf("lease: queue ticket for %v expired repeatedly", normalized)
			}
			continue
		}

		grant, acquireErr := h.client.Acquire(ctx, kudu.AcquireRequest{
			Resources:   normalized,
			TTL:         h.ttl,
			Holder:      holder,
			Purpose:     purpose,
			RequestedAt: h.now().UTC(),
		})
		if acquireErr == nil {
			h.adoptGrant(grant, normalized)
			h.cancelAllTickets(ctx)
			return Attempt{LeaseID: grant.Lease.ID}, nil
		}
		var denied *kudu.DeniedError
		var queueErr *kudu.QueueRequiredError
		if !errors.As(acquireErr, &denied) && !errors.As(acquireErr, &queueErr) {
			return Attempt{}, fmt.Errorf("lease: acquire %v: %w", normalized, acquireErr)
		}
		enqueued, enqueueErr := h.client.Enqueue(ctx, kudu.EnqueueRequest{
			Resources:   normalized,
			TTL:         h.ttl,
			Holder:      holder,
			Purpose:     purpose,
			RequestedAt: h.now().UTC(),
			WaitTTL:     h.ttl,
		})
		if enqueueErr != nil {
			return Attempt{}, fmt.Errorf("lease: enqueue %v: %w", normalized, enqueueErr)
		}
		if enqueued.Token == "" || enqueued.Ticket.ID == "" {
			return Attempt{}, fmt.Errorf("lease: enqueue %v returned no ticket token or id", normalized)
		}
		newTicket := &queueTicket{
			id:        enqueued.Ticket.ID,
			token:     enqueued.Token,
			keys:      append([]string(nil), normalized...),
			position:  enqueued.Ticket.Position,
			expiresAt: enqueued.Ticket.ExpiresAt,
		}
		h.mu.Lock()
		if h.tickets == nil {
			h.tickets = map[string]*queueTicket{}
		}
		h.tickets[key] = newTicket
		h.mu.Unlock()
		h.logf("queue ticket %s for %v at position %d", newTicket.id, normalized, newTicket.position)
		wait := &Wait{
			TicketID:  newTicket.id,
			Keys:      append([]string(nil), normalized...),
			Position:  newTicket.position,
			ExpiresAt: newTicket.expiresAt,
		}
		if denied != nil {
			wait.Blockers = denied.Blockers
		}
		if queueErr != nil {
			wait.WaitersAhead = len(queueErr.Waiters)
		}
		return Attempt{Wait: wait}, nil
	}
}

func (h *Holder) claimTicket(ctx context.Context, key string, ticket *queueTicket) (Attempt, bool, error) {
	h.mu.Lock()
	current := h.tickets[key]
	if current == nil || current.id != ticket.id {
		h.mu.Unlock()
		return Attempt{}, true, nil
	}
	copied := *current
	copied.keys = append([]string(nil), current.keys...)
	h.mu.Unlock()

	margin := h.ttl / 3
	if margin <= 0 {
		margin = time.Second
	}
	if !copied.expiresAt.IsZero() && !h.now().Add(margin).Before(copied.expiresAt) {
		renewed, renewErr := h.client.RenewWait(ctx, kudu.RenewWaitRequest{
			TicketID: copied.id, Token: copied.token, TTL: h.ttl,
		})
		if renewErr != nil {
			if errors.Is(renewErr, kudu.ErrWaitExpired) || errors.Is(renewErr, kudu.ErrWaitNotFound) {
				h.removeTicket(key, copied.id)
				return Attempt{}, true, nil
			}
			return Attempt{}, false, fmt.Errorf("lease: renew wait %s: %w", copied.id, renewErr)
		}
		if !renewed.Ticket.ExpiresAt.IsZero() {
			copied.expiresAt = renewed.Ticket.ExpiresAt
		}
		if renewed.Ticket.Position > 0 {
			copied.position = renewed.Ticket.Position
		}
		h.updateTicket(key, copied)
	}

	claim, claimErr := h.client.Claim(ctx, kudu.ClaimRequest{TicketID: copied.id, Token: copied.token})
	if claimErr != nil {
		if errors.Is(claimErr, kudu.ErrWaitExpired) || errors.Is(claimErr, kudu.ErrWaitNotFound) {
			h.removeTicket(key, copied.id)
			return Attempt{}, true, nil
		}
		return Attempt{}, false, fmt.Errorf("lease: claim %s: %w", copied.id, claimErr)
	}
	if claim.Granted {
		if claim.Lease == nil || claim.Token == "" {
			h.removeTicket(key, copied.id)
			return Attempt{}, false, fmt.Errorf("lease: claim %s returned no lease or token", copied.id)
		}
		h.removeTicket(key, copied.id)
		grant := kudu.Grant{
			Lease: *claim.Lease, Token: claim.Token,
			StateVersion: claim.StateVersion, HistoryError: claim.HistoryError,
		}
		h.logf("queue ticket %s granted lease %s for %v", copied.id, grant.Lease.ID, copied.keys)
		h.adoptGrant(grant, copied.keys)
		h.cancelAllTickets(ctx)
		return Attempt{LeaseID: grant.Lease.ID}, false, nil
	}
	wait := &Wait{
		TicketID:     copied.id,
		Keys:         append([]string(nil), copied.keys...),
		Position:     copied.position,
		WaitersAhead: claim.WaitersAhead,
		ExpiresAt:    copied.expiresAt,
		Blockers:     claim.Blockers,
	}
	if claim.Ticket != nil {
		if claim.Ticket.Position > 0 {
			wait.Position = claim.Ticket.Position
		}
		if !claim.Ticket.ExpiresAt.IsZero() {
			wait.ExpiresAt = claim.Ticket.ExpiresAt
			copied.expiresAt = claim.Ticket.ExpiresAt
		}
	}
	h.updateTicket(key, copied)
	return Attempt{Wait: wait}, false, nil
}

func (h *Holder) removeTicket(key, id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if current := h.tickets[key]; current != nil && current.id == id {
		delete(h.tickets, key)
	}
}

func (h *Holder) updateTicket(key string, ticket queueTicket) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if current := h.tickets[key]; current != nil && current.id == ticket.id {
		current.position = ticket.position
		current.expiresAt = ticket.expiresAt
	}
}

func (h *Holder) takeTicketsLocked() []*queueTicket {
	if len(h.tickets) == 0 {
		return nil
	}
	tickets := make([]*queueTicket, 0, len(h.tickets))
	for _, ticket := range h.tickets {
		copied := *ticket
		copied.keys = append([]string(nil), ticket.keys...)
		tickets = append(tickets, &copied)
	}
	h.tickets = map[string]*queueTicket{}
	return tickets
}

func (h *Holder) cancelAllTickets(ctx context.Context) error {
	h.mu.Lock()
	tickets := h.takeTicketsLocked()
	h.mu.Unlock()
	return h.cancelTickets(ctx, tickets)
}

func (h *Holder) cancelTickets(ctx context.Context, tickets []*queueTicket) error {
	var firstErr error
	for _, ticket := range tickets {
		_, cancelErr := h.client.CancelWait(ctx, kudu.CancelWaitRequest{
			TicketID: ticket.id, Token: ticket.token, Reason: "hartebeest lease holder released",
		})
		if cancelErr != nil && !errors.Is(cancelErr, kudu.ErrWaitNotFound) && !errors.Is(cancelErr, kudu.ErrWaitExpired) {
			h.logf("queue ticket %s cancel: %v", ticket.id, cancelErr)
			if firstErr == nil {
				firstErr = fmt.Errorf("lease: cancel queue ticket %s: %w", ticket.id, cancelErr)
			}
		}
	}
	return firstErr
}
