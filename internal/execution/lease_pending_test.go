// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/lease"
	"github.com/ayode-institute/hartebeest/internal/registry"
	"github.com/ayode-institute/kudu"
)

// deniedLease answers a fixed number of acquisitions with the store's refusal,
// then grants. The callbacks let a test observe the snapshot while the run is
// waiting and while it holds the lease.
type deniedLease struct {
	mu            sync.Mutex
	denies        int
	acquires      int
	blockers      []kudu.Blocker
	grant         kudu.Grant
	onAttempt     func(attempt int)
	onRelease     func()
	released      int
	enqueued      []kudu.EnqueueRequest
	claims        []kudu.ClaimRequest
	cancels       []kudu.CancelWaitRequest
	renewsWait    []kudu.RenewWaitRequest
	ticketID      string
	ticketToken   string
	ticketExpires time.Time
	acquireErr    error
	waitExpiry    time.Duration
}

func (d *deniedLease) Acquire(_ context.Context, _ kudu.AcquireRequest) (kudu.Grant, error) {
	d.mu.Lock()
	d.acquires++
	attempt := d.acquires
	onAttempt := d.onAttempt
	d.mu.Unlock()
	if onAttempt != nil {
		onAttempt(attempt)
	}
	if d.acquireErr != nil {
		return kudu.Grant{}, d.acquireErr
	}
	if attempt <= d.denies {
		return kudu.Grant{}, &kudu.DeniedError{Blockers: d.blockers}
	}
	return d.grant, nil
}

func (d *deniedLease) Enqueue(_ context.Context, req kudu.EnqueueRequest) (kudu.EnqueueResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.enqueued = append(d.enqueued, req)
	d.ticketID = "tkt_queue"
	d.ticketToken = "queue-token"
	expiry := req.WaitTTL
	if d.waitExpiry > 0 {
		expiry = d.waitExpiry
	}
	d.ticketExpires = time.Now().Add(expiry)
	view := kudu.WaitTicketView{
		WaitTicket: kudu.WaitTicket{ID: d.ticketID, ExpiresAt: d.ticketExpires},
		Position:   1,
	}
	return kudu.EnqueueResult{Ticket: view, Token: d.ticketToken}, nil
}

func (d *deniedLease) Claim(_ context.Context, req kudu.ClaimRequest) (kudu.ClaimResult, error) {
	d.mu.Lock()
	d.acquires++
	attempt := d.acquires
	onAttempt := d.onAttempt
	d.claims = append(d.claims, req)
	d.mu.Unlock()
	if onAttempt != nil {
		onAttempt(attempt)
	}
	if attempt <= d.denies {
		view := kudu.WaitTicketView{
			WaitTicket: kudu.WaitTicket{ID: d.ticketID, ExpiresAt: d.ticketExpires},
			Position:   1,
		}
		return kudu.ClaimResult{Granted: false, Ticket: &view, Blockers: d.blockers}, nil
	}
	return kudu.ClaimResult{Granted: true, Lease: &d.grant.Lease, Token: d.grant.Token}, nil
}

func (d *deniedLease) RenewWait(_ context.Context, req kudu.RenewWaitRequest) (kudu.RenewWaitResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.renewsWait = append(d.renewsWait, req)
	expiry := req.TTL
	if d.waitExpiry > 0 {
		expiry = d.waitExpiry
	}
	d.ticketExpires = time.Now().Add(expiry)
	view := kudu.WaitTicketView{
		WaitTicket: kudu.WaitTicket{ID: d.ticketID, ExpiresAt: d.ticketExpires},
		Position:   1,
	}
	return kudu.RenewWaitResult{Ticket: view}, nil
}

func (d *deniedLease) CancelWait(_ context.Context, req kudu.CancelWaitRequest) (kudu.CancelWaitResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cancels = append(d.cancels, req)
	return kudu.CancelWaitResult{}, nil
}

func (d *deniedLease) Renew(_ context.Context, _ kudu.RenewRequest) (kudu.RenewResult, error) {
	return kudu.RenewResult{}, nil
}

func (d *deniedLease) Release(_ context.Context, _ kudu.ReleaseRequest) (kudu.ReleaseResult, error) {
	d.mu.Lock()
	d.released++
	onRelease := d.onRelease
	d.mu.Unlock()
	if onRelease != nil {
		onRelease()
	}
	return kudu.ReleaseResult{}, nil
}

func (d *deniedLease) Shrink(_ context.Context, _ kudu.ShrinkRequest) (kudu.ShrinkResult, error) {
	return kudu.ShrinkResult{}, nil
}

func (d *deniedLease) Expand(_ context.Context, req kudu.ExpandRequest) (kudu.ExpandResult, error) {
	grants := make([]kudu.ResourceGrant, 0, len(req.Resources))
	for _, resource := range req.Resources {
		grants = append(grants, kudu.ResourceGrant{Resource: resource, Fence: 1})
	}
	return kudu.ExpandResult{Lease: kudu.Lease{ID: req.LeaseID, Resources: grants}}, nil
}

func (d *deniedLease) attempts() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.acquires
}

func blockedFixture(t *testing.T, client lease.Client, retry, timeout time.Duration) (*runFixture, planningRecord, Options) {
	t.Helper()
	fixture := newFixtureWithLocks(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}, map[string][]string{"implemented": {"build:global"}})
	runDir := filepath.Dir(fixture.planning)
	planning, err := loadPlanning(runDir)
	if err != nil {
		t.Fatalf("loadPlanning: %v", err)
	}
	// The lease snapshot lives in the storage-v2 state directory, but the fixture
	// does not need a full storage root to exercise it: freeze the directory the
	// writer would have been given.
	planning.StateDir = t.TempDir()
	encoded, err := json.Marshal(planning)
	if err != nil {
		t.Fatalf("encode planning: %v", err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "planning.json"), append(encoded, '\n'), 0o600); err != nil {
		t.Fatalf("write planning: %v", err)
	}
	if leaseRecordPath(planning) == "" {
		t.Fatal("the fixture must freeze a state directory for the lease snapshot")
	}
	options := fixture.options(fixture.planning)
	options.LeaseClient = client
	options.LeaseRetryInterval = retry
	options.LeasePendingTimeout = timeout
	return fixture, planning, options
}

// A held resource is normal serialization: the route records the pending key
// and holder, waits, then proceeds on the grant without a stopped transition.
func TestAHeldLeaseIsRecordedAndRetriedWithoutStopping(t *testing.T) {
	client := &deniedLease{denies: 2}
	var planning planningRecord
	client.onAttempt = func(attempt int) {
		if attempt != 2 {
			return
		}
		// The first denial has been recorded; the second attempt is about to run.
		record, err := readLeaseRecord(planning)
		if err != nil || record == nil {
			t.Fatalf("pending record: %+v %v", record, err)
		}
		if record.State != LeaseStatePending {
			t.Fatalf("state = %q, want %q", record.State, LeaseStatePending)
		}
		if record.Pending == nil || record.Pending.Attempt != 1 {
			t.Fatalf("pending = %+v, want attempt 1", record.Pending)
		}
		if len(record.Pending.Keys) != 1 || record.Pending.Keys[0] != "build:global" {
			t.Fatalf("pending keys = %v", record.Pending.Keys)
		}
		if len(record.Pending.Blockers) != 1 || record.Pending.Blockers[0].Resource != "build:global" {
			t.Fatalf("pending blockers = %+v", record.Pending.Blockers)
		}
		if record.Pending.TicketID != "tkt_queue" || record.Pending.Position != 1 || record.Pending.TicketExpiresAt == "" {
			t.Fatalf("pending ticket = %+v", record.Pending)
		}
		if len(record.Pending.Tickets) != 1 || record.Pending.Tickets[0].TicketID != "tkt_queue" ||
			len(record.Pending.Tickets[0].Keys) != 1 || record.Pending.Tickets[0].Keys[0] != "build:global" ||
			record.Pending.Tickets[0].Position != 1 || record.Pending.Tickets[0].ExpiresAt == "" {
			t.Fatalf("pending tickets = %+v", record.Pending.Tickets)
		}
		workflow, err := readWorkflowRecord(planning)
		if err != nil || workflow == nil {
			t.Fatalf("workflow pending: %+v %v", workflow, err)
		}
		if workflow.Status != StatusSuspended || workflow.Suspension == nil ||
			workflow.Suspension.Reason != ReasonLease || workflow.Suspension.Lease == nil ||
			workflow.Suspension.Lease.RetryCount != 1 ||
			len(workflow.Suspension.Lease.Pending) != 1 || workflow.Suspension.Lease.Pending[0] != "build:global" ||
			!strings.Contains(workflow.Suspension.Lease.HeldBy, "other/project#9") || workflow.Suspension.Lease.ExpiresAt == "" ||
			workflow.Suspension.Lease.TicketID != "tkt_queue" || workflow.Suspension.Lease.Position != 1 ||
			workflow.Suspension.Lease.TicketExpiresAt == "" {
			t.Fatalf("workflow wait = %+v", workflow)
		}
	}
	client.onRelease = func() {
		// The deferred release runs while the hold is still published.
		record, err := readLeaseRecord(planning)
		if err != nil || record == nil {
			t.Fatalf("held record: %+v %v", record, err)
		}
		if record.State != LeaseStateHeld || record.LeaseID != "lse_ours" {
			t.Fatalf("record = %+v, want the held lease", record)
		}
		if len(record.Keys) != 1 || record.Keys[0] != "build:global" {
			t.Fatalf("held keys = %v", record.Keys)
		}
		if record.ExpiresAt == "" {
			t.Fatal("held record must carry the expiry the holder knows")
		}
	}
	client.blockers = []kudu.Blocker{{
		Resource: "build:global", LeaseID: "lse_other",
		Holder:    kudu.Holder{Producer: "hartebeest", Subject: "other/project#9", Run: "run-other"},
		ExpiresAt: time.Date(2026, 12, 18, 5, 52, 52, 0, time.UTC),
		Fence:     20,
	}}
	client.grant = kudu.Grant{
		Lease: kudu.Lease{ID: "lse_ours", ExpiresAt: time.Now().Add(time.Hour)},
		Token: "tok",
	}
	_, loaded, options := blockedFixture(t, client, time.Millisecond, time.Second)
	planning = loaded

	outcome, err := Run(context.Background(), options)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if outcome.Stopped != "" {
		t.Fatalf("run stopped at %s, want it to proceed on the grant", outcome.Stopped)
	}
	if got := client.attempts(); got != 3 {
		t.Fatalf("acquisitions = %d, want two denials and one grant", got)
	}
	record, err := readLeaseRecord(planning)
	if err != nil || record == nil {
		t.Fatalf("final record: %+v %v", record, err)
	}
	if record.State != LeaseStateNone {
		t.Fatalf("final state = %q, want %q after release", record.State, LeaseStateNone)
	}
}

// The leaf is live while the route waits: a wait is not a stop, and a reader
// must have an instance to show.
func TestLeaseWaitKeepsTheLeafLive(t *testing.T) {
	client := &deniedLease{denies: 2}
	var liveSeen int
	liveKey := ""
	client.onAttempt = func(attempt int) {
		if attempt > 2 || liveKey == "" {
			return
		}
		if _, err := os.Lstat(filepath.Join(registryRootForTest, "_live", liveKey)); err == nil {
			liveSeen++
		}
	}
	client.blockers = []kudu.Blocker{{
		Resource: "build:global", LeaseID: "lse_other",
		Holder:    kudu.Holder{Producer: "hartebeest", Run: "run-other"},
		ExpiresAt: time.Now().Add(time.Hour),
	}}
	client.grant = kudu.Grant{Lease: kudu.Lease{ID: "lse_ours", ExpiresAt: time.Now().Add(time.Hour)}, Token: "tok"}
	_, planning, options := blockedFixture(t, client, time.Millisecond, time.Second)
	registryRootForTest = t.TempDir()
	planning.RegistryRoot = registryRootForTest
	planning.Project = "project"
	planning.Issue = 1
	leaf, err := registry.Leaf(registryRootForTest, planning.Project, planning.Issue)
	if err != nil {
		t.Fatal(err)
	}
	planning.RegistryLeaf = leaf
	liveKey = filepath.Base(leaf)
	if err := os.MkdirAll(leaf, 0o700); err != nil {
		t.Fatal(err)
	}
	rewritePlanning(t, filepath.Dir(options.RoutePath), planning)
	outcome, err := Run(context.Background(), options)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if outcome.Stopped != "" {
		t.Fatalf("run stopped: %s", outcome.Stopped)
	}
	if liveSeen != 2 {
		t.Fatalf("the leaf was live on %d of 2 waiting attempts, want both", liveSeen)
	}
}

// registryRootForTest is the root the live-link assertion reads. Only one
// lease-wait test uses it.
var registryRootForTest string

// rewritePlanning persists a planning record the test altered.
func rewritePlanning(t *testing.T, runDir string, planning planningRecord) {
	t.Helper()
	encoded, err := json.Marshal(planning)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "planning.json"), append(encoded, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Crossing the pending timeout marks the wait overdue but does not stop the
// route, release held keys, or cancel/recreate the queue ticket. The same
// ticket is claimed and granted.
func TestLeasePendingDeadlineMarksOverdueAndPreservesTicket(t *testing.T) {
	client := &deniedLease{denies: 3, blockers: []kudu.Blocker{{
		Resource: "build:global", LeaseID: "lse_other",
		Holder:    kudu.Holder{Producer: "hartebeest", Run: "run-other"},
		ExpiresAt: time.Date(2026, 12, 18, 5, 52, 52, 0, time.UTC),
		Fence:     20,
	}}}
	client.grant = kudu.Grant{
		Lease: kudu.Lease{ID: "lse_ours", ExpiresAt: time.Now().Add(time.Hour)},
		Token: "tok",
	}
	var planning planningRecord
	overdueSeen := false
	client.onAttempt = func(attempt int) {
		if attempt != 3 {
			return
		}
		record, err := readLeaseRecord(planning)
		if err != nil || record == nil || record.Pending == nil {
			t.Fatalf("pending record = %+v, %v", record, err)
		}
		if !record.Pending.Overdue {
			t.Fatalf("pending overdue = false, want true after the timeout")
		}
		if record.Pending.TicketID != "tkt_queue" || record.Pending.Position != 1 {
			t.Fatalf("pending ticket = %q position %d, want the preserved ticket", record.Pending.TicketID, record.Pending.Position)
		}
		if record.Pending.Attempt != 2 || record.Pending.Deadline == "" {
			t.Fatalf("pending record = %+v, want attempt 2 with deadline", record.Pending)
		}
		workflow, err := readWorkflowRecord(planning)
		if err != nil || workflow == nil || workflow.Suspension == nil || workflow.Suspension.Lease == nil {
			t.Fatalf("workflow = %+v, %v", workflow, err)
		}
		if workflow.Status != StatusSuspended || workflow.Suspension.Reason != ReasonLease ||
			!workflow.Suspension.Lease.Overdue || workflow.Suspension.Lease.TicketID != "tkt_queue" {
			t.Fatalf("workflow lease = %+v, want an overdue lease suspension with the ticket", workflow.Suspension.Lease)
		}
		overdueSeen = true
	}
	_, loaded, options := blockedFixture(t, client, 10*time.Millisecond, time.Millisecond)
	planning = loaded
	outcome, err := Run(context.Background(), options)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if outcome.Stopped != "" {
		t.Fatalf("run stopped at %s, want it to proceed on the grant", outcome.Stopped)
	}
	if !overdueSeen {
		t.Fatal("the overdue pending record was not observed")
	}
	if got := client.attempts(); got != 4 {
		t.Fatalf("acquisitions = %d, want three denials and one grant", got)
	}
	if len(client.enqueued) != 1 {
		t.Fatalf("enqueued = %d tickets, want one preserved ticket", len(client.enqueued))
	}
	if len(client.cancels) != 0 {
		t.Fatalf("cancels after overdue = %+v, want the ticket preserved until grant", client.cancels)
	}
	if len(client.claims) != 3 {
		t.Fatalf("claims = %d, want the same ticket claimed again", len(client.claims))
	}
	for _, claim := range client.claims {
		if claim.TicketID != "tkt_queue" || claim.Token != "queue-token" {
			t.Fatalf("claim = %+v, want the original queue ticket", claim)
		}
	}
	record, readErr := readLeaseRecord(planning)
	if readErr != nil || record == nil {
		t.Fatalf("record: %+v %v", record, readErr)
	}
	if record.State != LeaseStateNone {
		t.Fatalf("state = %q, want none after release", record.State)
	}
}

// Cancellation during the wait is a clean stop that names the blocker.
func TestLeasePendingCancellationStopsWithTheBlocker(t *testing.T) {
	client := &deniedLease{denies: 100, blockers: []kudu.Blocker{{
		Resource: "build:global", LeaseID: "lse_other",
		Holder:    kudu.Holder{Producer: "hartebeest", Run: "run-other"},
		ExpiresAt: time.Date(2026, 12, 18, 5, 52, 52, 0, time.UTC),
	}}}
	ctx, cancel := context.WithCancel(context.Background())
	client.onAttempt = func(int) { cancel() }
	_, planning, options := blockedFixture(t, client, time.Hour, time.Hour)
	_, err := Run(ctx, options)
	if err == nil {
		t.Fatal("Run() error = nil, want cancellation to stop")
	}
	for _, want := range []string{"canceled", "build:global", "hartebeest"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q must contain %q", err, want)
		}
	}
	workflow, workflowErr := readWorkflowRecord(planning)
	if workflowErr != nil || workflow == nil || workflow.Status != StatusSuspended ||
		workflow.Suspension == nil || workflow.Suspension.Reason != ReasonLease ||
		!strings.Contains(workflow.Suspension.Finding, "canceled") {
		t.Fatalf("workflow = %+v %v, want a cancelled lease suspension", workflow, workflowErr)
	}
	if len(client.cancels) != 1 || client.cancels[0].TicketID != "tkt_queue" {
		t.Fatalf("cancels after cancellation = %+v, want the pending ticket canceled", client.cancels)
	}
}

// QueueRequiredError from another waiter enters the queue behind the earlier
// waiters, renews the ticket while waiting, records the queue position, and
// grants through the ticket instead of bypassing it.
func TestLeaseQueueRequiredRecordsTicketAndRenewsWait(t *testing.T) {
	client := &deniedLease{
		denies: 1, // the first Claim is pending; the next Claim grants
		acquireErr: &kudu.QueueRequiredError{Waiters: []kudu.WaitTicketView{
			{WaitTicket: kudu.WaitTicket{ID: "tkt_a", ExpiresAt: time.Now().Add(time.Minute)}, Position: 1},
			{WaitTicket: kudu.WaitTicket{ID: "tkt_b", ExpiresAt: time.Now().Add(time.Minute)}, Position: 2},
		}},
		waitExpiry: time.Millisecond, // forces RenewWait before Claim in the 15m holder
	}
	client.blockers = []kudu.Blocker{{
		Resource: "build:global", LeaseID: "lse_other",
		Holder:    kudu.Holder{Producer: "hartebeest", Subject: "other/project#9", Run: "run-other"},
		ExpiresAt: time.Now().Add(time.Hour), Fence: 20,
	}}
	client.grant = kudu.Grant{Lease: kudu.Lease{ID: "lse_ours", ExpiresAt: time.Now().Add(time.Hour)}, Token: "tok"}
	planning := planningRecord{}
	client.onAttempt = func(attempt int) {
		if attempt != 2 {
			return
		}
		record, err := readLeaseRecord(planning)
		if err != nil || record == nil || record.Pending == nil {
			t.Fatalf("pending record = %+v, %v", record, err)
		}
		if record.Pending.TicketID != "tkt_queue" || record.Pending.Position != 1 || record.Pending.WaitersAhead != 2 {
			t.Fatalf("pending queue fields = %+v", record.Pending)
		}
		if len(record.Pending.Tickets) != 1 || record.Pending.Tickets[0].TicketID != "tkt_queue" || record.Pending.Tickets[0].WaitersAhead != 2 {
			t.Fatalf("pending tickets = %+v", record.Pending.Tickets)
		}
	}
	_, loaded, options := blockedFixture(t, client, time.Millisecond, time.Second)
	planning = loaded
	outcome, err := Run(context.Background(), options)
	if err != nil || outcome.Stopped != "" {
		t.Fatalf("Run = %+v, %v", outcome, err)
	}
	if len(client.enqueued) != 1 || len(client.renewsWait) == 0 {
		t.Fatalf("queue calls = enqueue %d renew-wait %d, want enqueued and renewed", len(client.enqueued), len(client.renewsWait))
	}
	if client.enqueued[0].Holder.Producer != "hartebeest" || client.renewsWait[0].TicketID != "tkt_queue" || client.renewsWait[0].Token != "queue-token" {
		t.Fatalf("queue requests = enqueue %+v renew %+v", client.enqueued[0], client.renewsWait[0])
	}
	if len(client.cancels) != 0 {
		t.Fatalf("granted ticket was canceled: %+v", client.cancels)
	}
}

type failingLease struct{ err error }

func (f failingLease) Acquire(context.Context, kudu.AcquireRequest) (kudu.Grant, error) {
	return kudu.Grant{}, f.err
}
func (f failingLease) Renew(context.Context, kudu.RenewRequest) (kudu.RenewResult, error) {
	return kudu.RenewResult{}, nil
}
func (f failingLease) Release(context.Context, kudu.ReleaseRequest) (kudu.ReleaseResult, error) {
	return kudu.ReleaseResult{}, nil
}
func (f failingLease) Shrink(context.Context, kudu.ShrinkRequest) (kudu.ShrinkResult, error) {
	return kudu.ShrinkResult{}, nil
}
func (f failingLease) Expand(context.Context, kudu.ExpandRequest) (kudu.ExpandResult, error) {
	return kudu.ExpandResult{}, f.err
}
func (f failingLease) Enqueue(context.Context, kudu.EnqueueRequest) (kudu.EnqueueResult, error) {
	return kudu.EnqueueResult{}, f.err
}
func (f failingLease) Claim(context.Context, kudu.ClaimRequest) (kudu.ClaimResult, error) {
	return kudu.ClaimResult{}, f.err
}
func (f failingLease) RenewWait(context.Context, kudu.RenewWaitRequest) (kudu.RenewWaitResult, error) {
	return kudu.RenewWaitResult{}, f.err
}
func (f failingLease) CancelWait(context.Context, kudu.CancelWaitRequest) (kudu.CancelWaitResult, error) {
	return kudu.CancelWaitResult{}, f.err
}

// A real infrastructure error is not contention: it stops as before and is not
// retried.
func TestLeaseInfrastructureErrorStillStops(t *testing.T) {
	_, planning, options := blockedFixture(t, failingLease{err: errors.New("store broken")}, time.Millisecond, time.Second)
	_, err := Run(context.Background(), options)
	if err == nil || !strings.Contains(err.Error(), "store broken") {
		t.Fatalf("error = %v, want the infrastructure cause", err)
	}
	record, readErr := readLeaseRecord(planning)
	if readErr != nil || record == nil {
		t.Fatalf("record: %+v %v", record, readErr)
	}
	if record.State != LeaseStateNone {
		t.Fatalf("state = %q, want none", record.State)
	}
}

func TestLeaseRetryDelayBacksOffAndIsBounded(t *testing.T) {
	if got := leaseRetryDelay(time.Second, 1); got != time.Second {
		t.Fatalf("attempt 1 = %s, want the base interval", got)
	}
	if got := leaseRetryDelay(time.Second, 3); got != 4*time.Second {
		t.Fatalf("attempt 3 = %s, want 4s", got)
	}
	if got := leaseRetryDelay(time.Second, 100); got != maxLeaseRetryInterval {
		t.Fatalf("a long wait = %s, want the bounded maximum", got)
	}
}
