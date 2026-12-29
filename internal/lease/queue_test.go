// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package lease

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ayode-institute/kudu"
)

func queueTicketView(id string, position int, expires time.Time) kudu.WaitTicketView {
	return kudu.WaitTicketView{
		WaitTicket: kudu.WaitTicket{ID: id, ExpiresAt: expires},
		Position:   position,
	}
}

// A denial enqueues a ticket and returns a pending wait; the next poll claims
// that same ticket, and a grant adopts a fresh lease without a second Enqueue.
func TestEnsureQueuedEnqueuesClaimsAndAdoptsFreshLease(t *testing.T) {
	now := time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)
	clock := &now
	blocker := kudu.Blocker{
		Resource: "build:global", LeaseID: "lse_other",
		Holder: kudu.Holder{Producer: "other", Run: "run-other"}, ExpiresAt: now.Add(time.Hour),
	}
	client := &fakeClient{}
	claims := 0
	client.acquireErr = &kudu.DeniedError{Blockers: []kudu.Blocker{blocker}}
	client.enqueueFunc = func(req kudu.EnqueueRequest) (kudu.EnqueueResult, error) {
		if len(req.Resources) != 1 || req.Resources[0] != "build:global" {
			t.Fatalf("enqueue resources = %v", req.Resources)
		}
		if req.TTL != 15*time.Minute || req.WaitTTL != 15*time.Minute {
			t.Fatalf("enqueue timing = ttl %s wait %s", req.TTL, req.WaitTTL)
		}
		return kudu.EnqueueResult{
			Ticket: queueTicketView("tkt_1", 2, now.Add(15*time.Minute)),
			Token:  "queue-token",
		}, nil
	}
	client.claimFunc = func(req kudu.ClaimRequest) (kudu.ClaimResult, error) {
		claims++
		if req.TicketID != "tkt_1" || req.Token != "queue-token" {
			t.Fatalf("claim = %+v, want ticket identity", req)
		}
		if claims == 1 {
			view := queueTicketView("tkt_1", 1, now.Add(15*time.Minute))
			return kudu.ClaimResult{
				Granted: false, Ticket: &view, WaitersAhead: 0,
				Blockers: []kudu.Blocker{blocker},
			}, nil
		}
		return kudu.ClaimResult{
			Granted: true,
			Lease:   &kudu.Lease{ID: "lse_fresh", Resources: []kudu.ResourceGrant{{Resource: "build:global", Fence: 9}}, ExpiresAt: now.Add(time.Hour)},
			Token:   "fresh-token",
		}, nil
	}
	holder := New(client, WithTTL(15*time.Minute), WithClock(func() time.Time { return *clock }))

	attempt, err := holder.EnsureQueued(context.Background(), []string{"build:global"}, holderInput, "delivery")
	if err != nil {
		t.Fatalf("first EnsureQueued: %v", err)
	}
	if attempt.LeaseID != "" || attempt.Wait == nil {
		t.Fatalf("first attempt = %+v, want pending wait", attempt)
	}
	wait := attempt.Wait
	if wait.TicketID != "tkt_1" || wait.Position != 2 || wait.WaitersAhead != 0 || !wait.ExpiresAt.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("first wait = %+v", wait)
	}
	if len(wait.Blockers) != 1 || wait.Blockers[0].Resource != "build:global" {
		t.Fatalf("first wait blockers = %+v", wait.Blockers)
	}
	if len(client.claims) != 0 {
		t.Fatal("enqueue poll claimed the ticket in the same attempt")
	}

	attempt, err = holder.EnsureQueued(context.Background(), []string{"build:global"}, holderInput, "delivery")
	if err != nil {
		t.Fatalf("second EnsureQueued: %v", err)
	}
	if attempt.Wait == nil || attempt.Wait.TicketID != "tkt_1" || attempt.Wait.Position != 1 || len(attempt.Wait.Blockers) != 1 {
		t.Fatalf("second wait = %+v", attempt)
	}

	attempt, err = holder.EnsureQueued(context.Background(), []string{"build:global"}, holderInput, "delivery")
	if err != nil {
		t.Fatalf("third EnsureQueued: %v", err)
	}
	if attempt.LeaseID != "lse_fresh" || attempt.Wait != nil {
		t.Fatalf("third attempt = %+v, want fresh lease", attempt)
	}
	if holder.ID() != "lse_fresh" {
		t.Fatalf("holder id = %q, want lse_fresh", holder.ID())
	}
	acquire, _, _, _ := client.counts()
	if acquire != 1 || len(client.enqueues) != 1 || len(client.claims) != 2 {
		t.Fatalf("calls acquire=%d enqueue=%d claim=%d, want 1/1/2", acquire, len(client.enqueues), len(client.claims))
	}
	if err := holder.Release(context.Background()); err != nil {
		t.Fatalf("release: %v", err)
	}
}

// QueueRequiredError from a pending overlapping waiter also enters the queue,
// and a long wait renews the ticket TTL with the ticket token.
func TestEnsureQueuedHandlesQueueRequiredAndRenewsWait(t *testing.T) {
	now := time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)
	clock := &now
	client := &fakeClient{}
	client.acquireErr = &kudu.QueueRequiredError{Waiters: []kudu.WaitTicketView{
		queueTicketView("tkt_a", 1, now.Add(15*time.Minute)),
		queueTicketView("tkt_b", 2, now.Add(15*time.Minute)),
	}}
	client.enqueueFunc = func(kudu.EnqueueRequest) (kudu.EnqueueResult, error) {
		return kudu.EnqueueResult{
			Ticket: queueTicketView("tkt_ours", 3, now.Add(15*time.Minute)),
			Token:  "our-token",
		}, nil
	}
	client.renewWaitFunc = func(req kudu.RenewWaitRequest) (kudu.RenewWaitResult, error) {
		if req.TicketID != "tkt_ours" || req.Token != "our-token" || req.TTL != 15*time.Minute {
			t.Fatalf("renew wait = %+v", req)
		}
		return kudu.RenewWaitResult{Ticket: queueTicketView("tkt_ours", 2, now.Add(15*time.Minute))}, nil
	}
	client.claimFunc = func(kudu.ClaimRequest) (kudu.ClaimResult, error) {
		view := queueTicketView("tkt_ours", 1, now.Add(15*time.Minute))
		return kudu.ClaimResult{Granted: false, Ticket: &view, WaitersAhead: 0}, nil
	}
	holder := New(client, WithTTL(15*time.Minute), WithClock(func() time.Time { return *clock }))

	attempt, err := holder.EnsureQueued(context.Background(), []string{"build:global"}, holderInput, "delivery")
	if err != nil {
		t.Fatal(err)
	}
	if attempt.Wait == nil || attempt.Wait.TicketID != "tkt_ours" || attempt.Wait.Position != 3 || attempt.Wait.WaitersAhead != 2 {
		t.Fatalf("queue wait = %+v", attempt.Wait)
	}
	if len(client.claims) != 0 || len(client.renewsWait) != 0 {
		t.Fatal("first attempt should only enqueue")
	}

	// With five minutes left on a fifteen-minute wait, the next poll renews
	// first and then claims the ticket.
	*clock = clock.Add(10 * time.Minute)
	attempt, err = holder.EnsureQueued(context.Background(), []string{"build:global"}, holderInput, "delivery")
	if err != nil {
		t.Fatal(err)
	}
	if len(client.renewsWait) != 1 || len(client.claims) != 1 {
		t.Fatalf("renew/claim counts = %d/%d, want 1/1", len(client.renewsWait), len(client.claims))
	}
	if attempt.Wait == nil || attempt.Wait.Position != 1 || !attempt.Wait.ExpiresAt.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("renewed wait = %+v", attempt.Wait)
	}
}

// A grant cancels any tickets left for other candidates, and Release cancels a
// pending ticket. Cancellation is idempotent across double Release.
func TestEnsureQueuedCancelsOtherTicketsAndReleaseCancelsPending(t *testing.T) {
	client := &fakeClient{}
	client.acquireErr = &kudu.DeniedError{Blockers: []kudu.Blocker{{Resource: "resource-a", LeaseID: "lse_other"}}}
	client.enqueueFunc = func(req kudu.EnqueueRequest) (kudu.EnqueueResult, error) {
		id := "tkt_" + strings.Join(req.Resources, "_")
		return kudu.EnqueueResult{Ticket: queueTicketView(id, 1, time.Now().Add(time.Hour)), Token: "token-" + id}, nil
	}
	client.cancelFunc = func(req kudu.CancelWaitRequest) (kudu.CancelWaitResult, error) {
		if !strings.HasPrefix(req.TicketID, "tkt_") || !strings.HasPrefix(req.Token, "token-") {
			t.Fatalf("cancel request = %+v", req)
		}
		return kudu.CancelWaitResult{}, nil
	}
	holder := New(client, WithTTL(time.Hour))
	if attempt, err := holder.EnsureQueued(context.Background(), []string{"resource-a"}, holderInput, "delivery"); err != nil || attempt.Wait == nil {
		t.Fatalf("queue alpha = %+v, %v", attempt, err)
	}
	// A direct grant for another candidate cancels the earlier pending ticket.
	client.mu.Lock()
	client.acquireErr = nil
	client.mu.Unlock()
	attempt, err := holder.EnsureQueued(context.Background(), []string{"resource-b"}, holderInput, "delivery")
	if err != nil || attempt.LeaseID == "" {
		t.Fatalf("grant beta = %+v, %v", attempt, err)
	}
	if len(client.cancels) != 1 || client.cancels[0].TicketID != "tkt_resource-a" || client.cancels[0].Token != "token-tkt_resource-a" {
		t.Fatalf("cancels after grant = %+v", client.cancels)
	}
	if err := holder.Release(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Waiting only: Release cancels the one outstanding ticket.
	client2 := &fakeClient{}
	client2.acquireErr = &kudu.DeniedError{Blockers: []kudu.Blocker{{Resource: "resource-c", LeaseID: "lse_other"}}}
	client2.enqueueFunc = func(kudu.EnqueueRequest) (kudu.EnqueueResult, error) {
		return kudu.EnqueueResult{Ticket: queueTicketView("tkt_pending", 1, time.Now().Add(time.Hour)), Token: "pending-token"}, nil
	}
	queueHolder := New(client2, WithTTL(time.Hour))
	if attempt, err := queueHolder.EnsureQueued(context.Background(), []string{"resource-c"}, holderInput, "delivery"); err != nil || attempt.Wait == nil {
		t.Fatalf("queue pending = %+v, %v", attempt, err)
	}
	if err := queueHolder.Release(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := queueHolder.Release(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(client2.cancels) != 1 || client2.cancels[0].TicketID != "tkt_pending" || client2.cancels[0].Token != "pending-token" {
		t.Fatalf("cancels after release = %+v", client2.cancels)
	}
}

// An expired ticket is dropped and recreated on the next poll instead of
// blocking the holder forever.
func TestEnsureQueuedRecreatesExpiredTicket(t *testing.T) {
	client := &fakeClient{}
	client.acquireErr = &kudu.DeniedError{Blockers: []kudu.Blocker{{Resource: "build:global", LeaseID: "lse_other"}}}
	enqueues := 0
	client.enqueueFunc = func(kudu.EnqueueRequest) (kudu.EnqueueResult, error) {
		enqueues++
		return kudu.EnqueueResult{
			Ticket: queueTicketView("tkt_"+string(rune('0'+enqueues)), 1, time.Now().Add(time.Hour)),
			Token:  "token-" + string(rune('0'+enqueues)),
		}, nil
	}
	client.claimFunc = func(req kudu.ClaimRequest) (kudu.ClaimResult, error) {
		if req.TicketID == "tkt_1" {
			return kudu.ClaimResult{}, kudu.ErrWaitExpired
		}
		view := queueTicketView(req.TicketID, 1, time.Now().Add(time.Hour))
		return kudu.ClaimResult{Granted: false, Ticket: &view}, nil
	}
	holder := New(client, WithTTL(time.Hour))
	if attempt, err := holder.EnsureQueued(context.Background(), []string{"build:global"}, holderInput, "delivery"); err != nil || attempt.Wait == nil {
		t.Fatalf("first queue = %+v, %v", attempt, err)
	}
	attempt, err := holder.EnsureQueued(context.Background(), []string{"build:global"}, holderInput, "delivery")
	if err != nil {
		t.Fatal(err)
	}
	if attempt.Wait == nil || attempt.Wait.TicketID != "tkt_2" {
		t.Fatalf("recreated wait = %+v, want tkt_2", attempt.Wait)
	}
	if len(client.enqueues) != 2 || len(client.claims) != 1 {
		t.Fatalf("enqueue/claim counts = %d/%d, want 2/1", len(client.enqueues), len(client.claims))
	}
	_ = holder.Release(context.Background())
}

// A queue-governed expansion keeps the existing lease intact and returns a
// pending wait; a later expansion succeeds under the same lease id.
func TestEnsureQueuedExpansionReturnsWaitAndKeepsTheHold(t *testing.T) {
	client := &fakeClient{}
	holder := New(client, WithTTL(time.Hour))
	if attempt, err := holder.EnsureQueued(context.Background(), []string{"build:global"}, holderInput, "delivery"); err != nil || attempt.LeaseID == "" {
		t.Fatalf("initial = %+v, %v", attempt, err)
	}
	client.mu.Lock()
	client.expandErr = &kudu.QueueRequiredError{Waiters: []kudu.WaitTicketView{
		queueTicketView("tkt_a", 1, time.Now().Add(time.Hour)),
		queueTicketView("tkt_b", 2, time.Now().Add(time.Hour)),
	}}
	client.mu.Unlock()
	attempt, err := holder.EnsureExpandingQueued(context.Background(), []string{"build:global", "resource:dev/api/beta"}, holderInput, "delivery")
	if err != nil || attempt.Wait == nil {
		t.Fatalf("expansion attempt = %+v, %v", attempt, err)
	}
	if attempt.Wait.TicketID != "" || attempt.Wait.WaitersAhead != 2 || len(attempt.Wait.Keys) != 1 || attempt.Wait.Keys[0] != "resource:dev/api/beta" {
		t.Fatalf("expansion wait = %+v", attempt.Wait)
	}
	if got := holder.Keys(); len(got) != 1 || got[0] != "build:global" {
		t.Fatalf("keys after queue-governed expansion = %v", got)
	}
	client.mu.Lock()
	client.expandErr = nil
	client.mu.Unlock()
	attempt, err = holder.EnsureExpandingQueued(context.Background(), []string{"build:global", "resource:dev/api/beta"}, holderInput, "delivery")
	if err != nil || attempt.LeaseID == "" {
		t.Fatalf("retried expansion = %+v, %v", attempt, err)
	}
	if got := holder.Keys(); len(got) != 2 {
		t.Fatalf("keys after expansion = %v", got)
	}
	_ = holder.Release(context.Background())
}

func TestEnsureQueuedSurfacesNonContentionErrors(t *testing.T) {
	client := &fakeClient{enqueueFunc: func(kudu.EnqueueRequest) (kudu.EnqueueResult, error) {
		return kudu.EnqueueResult{}, errors.New("store broken")
	}}
	client.acquireErr = &kudu.DeniedError{Blockers: []kudu.Blocker{{Resource: "alpha", LeaseID: "lse_other"}}}
	holder := New(client, WithTTL(time.Hour))
	if _, err := holder.EnsureQueued(context.Background(), []string{"alpha"}, holderInput, "delivery"); err == nil || !strings.Contains(err.Error(), "store broken") {
		t.Fatalf("error = %v, want store failure", err)
	}
}
