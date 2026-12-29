// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package lease

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ayode-institute/kudu"
)

// fakeClient records what the holder asked for and answers as told.
type fakeClient struct {
	mu            sync.Mutex
	acquires      []kudu.AcquireRequest
	renews        []kudu.RenewRequest
	releases      []kudu.ReleaseRequest
	shrinks       []kudu.ShrinkRequest
	expands       []kudu.ExpandRequest
	enqueues      []kudu.EnqueueRequest
	claims        []kudu.ClaimRequest
	renewsWait    []kudu.RenewWaitRequest
	cancels       []kudu.CancelWaitRequest
	enqueueFunc   func(kudu.EnqueueRequest) (kudu.EnqueueResult, error)
	claimFunc     func(kudu.ClaimRequest) (kudu.ClaimResult, error)
	renewWaitFunc func(kudu.RenewWaitRequest) (kudu.RenewWaitResult, error)
	cancelFunc    func(kudu.CancelWaitRequest) (kudu.CancelWaitResult, error)
	acquireErr    error
	renewErr      error
	expandErr     error
	shrinkRelease bool
	grant         kudu.Grant
}

func (f *fakeClient) Acquire(_ context.Context, req kudu.AcquireRequest) (kudu.Grant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acquires = append(f.acquires, req)
	if f.acquireErr != nil {
		return kudu.Grant{}, f.acquireErr
	}
	if f.grant.Lease.ID != "" {
		return f.grant, nil
	}
	return kudu.Grant{Lease: kudu.Lease{ID: "lse_1"}, Token: "tok"}, nil
}

func (f *fakeClient) Renew(_ context.Context, req kudu.RenewRequest) (kudu.RenewResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renews = append(f.renews, req)
	return kudu.RenewResult{}, f.renewErr
}

func (f *fakeClient) Release(_ context.Context, req kudu.ReleaseRequest) (kudu.ReleaseResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releases = append(f.releases, req)
	return kudu.ReleaseResult{}, nil
}

func (f *fakeClient) Shrink(_ context.Context, req kudu.ShrinkRequest) (kudu.ShrinkResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shrinks = append(f.shrinks, req)
	if f.shrinkRelease {
		return kudu.ShrinkResult{Released: true}, nil
	}
	return kudu.ShrinkResult{}, nil
}

func (f *fakeClient) Expand(_ context.Context, req kudu.ExpandRequest) (kudu.ExpandResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.expands = append(f.expands, req)
	if f.expandErr != nil {
		return kudu.ExpandResult{}, f.expandErr
	}
	grants := make([]kudu.ResourceGrant, 0, len(req.Resources))
	for _, resource := range req.Resources {
		grants = append(grants, kudu.ResourceGrant{Resource: resource, Fence: 1})
	}
	return kudu.ExpandResult{Lease: kudu.Lease{ID: req.LeaseID, Resources: grants}}, nil
}

func (f *fakeClient) Enqueue(_ context.Context, req kudu.EnqueueRequest) (kudu.EnqueueResult, error) {
	f.mu.Lock()
	f.enqueues = append(f.enqueues, req)
	fn := f.enqueueFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(req)
	}
	return kudu.EnqueueResult{}, errors.New("unexpected Enqueue")
}

func (f *fakeClient) Claim(_ context.Context, req kudu.ClaimRequest) (kudu.ClaimResult, error) {
	f.mu.Lock()
	f.claims = append(f.claims, req)
	fn := f.claimFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(req)
	}
	return kudu.ClaimResult{}, errors.New("unexpected Claim")
}

func (f *fakeClient) RenewWait(_ context.Context, req kudu.RenewWaitRequest) (kudu.RenewWaitResult, error) {
	f.mu.Lock()
	f.renewsWait = append(f.renewsWait, req)
	fn := f.renewWaitFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(req)
	}
	return kudu.RenewWaitResult{}, errors.New("unexpected RenewWait")
}

func (f *fakeClient) CancelWait(_ context.Context, req kudu.CancelWaitRequest) (kudu.CancelWaitResult, error) {
	f.mu.Lock()
	f.cancels = append(f.cancels, req)
	fn := f.cancelFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(req)
	}
	return kudu.CancelWaitResult{}, nil
}

func (f *fakeClient) expandCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.expands)
}

func (f *fakeClient) counts() (acquire, renew, release, shrink int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.acquires), len(f.renews), len(f.releases), len(f.shrinks)
}

var holderInput = kudu.HolderInput{Producer: "hartebeest", Run: "run-1"}

// TestObserverSeesTheHoldAndItsRelease pins the snapshot a reader publishes: the
// id, keys and expiry appear on acquisition, the keys shrink with the hold, and
// release reports an empty snapshot. The token never appears.
func TestObserverSeesTheHoldAndItsRelease(t *testing.T) {
	acquired := time.Date(2026, 12, 18, 5, 22, 52, 0, time.UTC)
	expires := acquired.Add(time.Hour)
	client := &fakeClient{}
	client.grant = kudu.Grant{
		Lease: kudu.Lease{ID: "lse_9", AcquiredAt: acquired, ExpiresAt: expires},
		Token: "tok",
	}
	var snapshots []Snapshot
	holder := New(client, WithTTL(time.Hour), WithObserver(func(snapshot Snapshot) {
		snapshots = append(snapshots, snapshot)
	}))
	if _, err := holder.Ensure(context.Background(), []string{"build:global", "resource:dev/api/alpha"}, holderInput, "delivery"); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	if len(snapshots) != 1 {
		t.Fatalf("snapshots = %d, want one on acquisition", len(snapshots))
	}
	if got := snapshots[0]; got.ID != "lse_9" || len(got.Keys) != 2 || !got.ExpiresAt.Equal(expires) || !got.AcquiredAt.Equal(acquired) {
		t.Fatalf("acquisition snapshot = %+v", got)
	}
	if err := holder.Shrink(context.Background(), []string{"build:global"}); err != nil {
		t.Fatalf("Shrink() error = %v", err)
	}
	if len(snapshots) != 2 || len(snapshots[1].Keys) != 1 || snapshots[1].Keys[0] != "resource:dev/api/alpha" {
		t.Fatalf("shrink snapshot = %+v", snapshots)
	}
	if err := holder.Release(context.Background()); err != nil {
		t.Fatalf("Release() error = %v", err)
	}
	if len(snapshots) != 3 || snapshots[2].ID != "" {
		t.Fatalf("release snapshot = %+v, want an empty hold", snapshots)
	}
}

// TestEnsureAcquiresOnceForTheSegment is the rule the design rests on: the first
// locked step's keys are the segment's, and every later step reuses that lease.
func TestEnsureAcquiresOnceForTheSegment(t *testing.T) {
	client := &fakeClient{}
	holder := New(client, WithTTL(time.Hour))

	id, err := holder.Ensure(context.Background(), []string{"build:global", "resource:dev/api/alpha"}, holderInput, "delivery")
	if err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	if id != "lse_1" {
		t.Fatalf("id = %q", id)
	}
	again, err := holder.Ensure(context.Background(), []string{"resource:dev/api/alpha"}, holderInput, "delivery")
	if err != nil {
		t.Fatalf("second Ensure() error = %v", err)
	}
	if again != id {
		t.Fatalf("second Ensure() id = %q, want the same lease %q", again, id)
	}
	if acquire, _, _, _ := client.counts(); acquire != 1 {
		t.Fatalf("acquires = %d, want exactly one for the segment", acquire)
	}
	if got := holder.Keys(); len(got) != 2 || got[0] != "build:global" || got[1] != "resource:dev/api/alpha" {
		t.Fatalf("keys = %v, want the first step's sorted set", got)
	}
}

// A later step that needs a key outside the held set expands the same lease.
// The existing grants stay held, so re-entering a span does not release the
// keys of spans that are still open.
func TestEnsureExpandsTheSegment(t *testing.T) {
	client := &fakeClient{}
	holder := New(client, WithTTL(time.Hour))
	if _, err := holder.Ensure(context.Background(), []string{"build:global"}, holderInput, "delivery"); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	id, err := holder.EnsureExpanding(context.Background(), []string{"build:global", "resource:dev/api/beta"}, holderInput, "delivery")
	if err != nil {
		t.Fatalf("expanding Ensure() error = %v", err)
	}
	if id != "lse_1" {
		t.Fatalf("id = %q, want the same lease", id)
	}
	if got := client.expandCount(); got != 1 {
		t.Fatalf("expands = %d, want 1", got)
	}
	if got := holder.Keys(); len(got) != 2 || got[0] != "build:global" || got[1] != "resource:dev/api/beta" {
		t.Fatalf("keys = %v, want the expanded set", got)
	}
	if acquire, _, _, _ := client.counts(); acquire != 1 {
		t.Fatalf("acquires = %d, want the expansion to reuse the lease", acquire)
	}
}

// TestEnsureRefusesAnEmptyStep keeps a locked step from meaning nothing.
func TestEnsureRefusesAnEmptyStep(t *testing.T) {
	holder := New(&fakeClient{}, WithTTL(time.Hour))
	if _, err := holder.Ensure(context.Background(), []string{"  ", ""}, holderInput, "delivery"); !errors.Is(err, ErrNoKeys) {
		t.Fatalf("error = %v, want ErrNoKeys", err)
	}
}

// TestRenewRunsWhileTheHoldStands proves the holder keeps the lease alive on its
// own goroutine, at a third of the TTL, and stops when released.
func TestRenewRunsWhileTheHoldStands(t *testing.T) {
	client := &fakeClient{}
	holder := New(client, WithTTL(30*time.Millisecond))
	if _, err := holder.Ensure(context.Background(), []string{"build:global"}, holderInput, "delivery"); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, renew, _, _ := client.counts(); renew > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no renewal was attempted")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := holder.Release(context.Background()); err != nil {
		t.Fatalf("Release() error = %v", err)
	}
	_, renewAfter, release, _ := client.counts()
	time.Sleep(60 * time.Millisecond)
	_, renewLater, _, _ := client.counts()
	if renewLater != renewAfter {
		t.Fatalf("renewals continued after release: %d then %d", renewAfter, renewLater)
	}
	if release != 1 {
		t.Fatalf("releases = %d, want 1", release)
	}
}

// TestFailedRenewalIsALostHold: a holder that cannot renew must stop the route,
// not carry on working under a lease the store no longer recognises.
func TestFailedRenewalIsALostHold(t *testing.T) {
	client := &fakeClient{renewErr: kudu.ErrLeaseExpired}
	holder := New(client, WithTTL(30*time.Millisecond))
	if _, err := holder.Ensure(context.Background(), []string{"build:global"}, holderInput, "delivery"); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for holder.Lost() == nil {
		if time.Now().After(deadline) {
			t.Fatal("a failed renewal was not reported as a lost hold")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !errors.Is(holder.Lost(), ErrLost) {
		t.Fatalf("Lost() = %v, want ErrLost", holder.Lost())
	}
	if _, err := holder.Ensure(context.Background(), []string{"build:global"}, holderInput, "delivery"); !errors.Is(err, ErrLost) {
		t.Fatalf("Ensure() after loss = %v, want ErrLost", err)
	}
	_ = holder.Release(context.Background())
}

// TestShrinkDropsAKey proves the build slot can be handed back while the stack
// keys continue, and that a key that is not held cannot be dropped.
func TestShrinkDropsAKey(t *testing.T) {
	client := &fakeClient{}
	holder := New(client, WithTTL(time.Hour))
	if _, err := holder.Ensure(context.Background(), []string{"build:global", "resource:dev/api/alpha"}, holderInput, "delivery"); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	if err := holder.Shrink(context.Background(), []string{"build:global"}); err != nil {
		t.Fatalf("Shrink() error = %v", err)
	}
	if got := holder.Keys(); len(got) != 1 || got[0] != "resource:dev/api/alpha" {
		t.Fatalf("keys after shrink = %v", got)
	}
	if _, _, _, shrink := client.counts(); shrink != 1 {
		t.Fatalf("shrinks = %d, want 1", shrink)
	}
	if err := holder.Shrink(context.Background(), []string{"build:global"}); err == nil {
		t.Fatal("shrinking a key that is not held was accepted")
	}
	if _, err := holder.Ensure(context.Background(), []string{"build:global"}, holderInput, "delivery"); !errors.Is(err, ErrWidens) {
		t.Fatalf("legacy Ensure() of a shrunk key = %v, want ErrWidens", err)
	}
	if _, err := holder.EnsureExpanding(context.Background(), []string{"build:global"}, holderInput, "delivery"); err != nil {
		t.Fatalf("EnsureExpanding() of a shrunk key = %v, want an expansion", err)
	}
	if got := client.expandCount(); got != 1 {
		t.Fatalf("expands = %d, want the dropped key re-added", got)
	}
}

// Dropping the last key ends the lease; a later key is a new acquisition, not a
// widening of a lease that no longer exists.
func TestShrinkToEmptyEndsTheLeaseForANewAcquisition(t *testing.T) {
	client := &fakeClient{shrinkRelease: true}
	holder := New(client, WithTTL(time.Hour))
	if _, err := holder.Ensure(context.Background(), []string{"build:global"}, holderInput, "delivery"); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	if err := holder.Shrink(context.Background(), []string{"build:global"}); err != nil {
		t.Fatalf("Shrink() error = %v", err)
	}
	if got := holder.Keys(); len(got) != 0 {
		t.Fatalf("keys after release = %v, want none", got)
	}
	if id := holder.ID(); id != "" {
		t.Fatalf("id after release = %q, want empty", id)
	}
	if _, err := holder.EnsureExpanding(context.Background(), []string{"build:global"}, holderInput, "delivery"); err != nil {
		t.Fatalf("EnsureExpanding() after release = %v", err)
	}
	if acquire, _, _, _ := client.counts(); acquire != 2 {
		t.Fatalf("acquires = %d, want a new acquisition after the release", acquire)
	}
	if got := client.expandCount(); got != 0 {
		t.Fatalf("expands = %d, want a new acquisition, not an expansion", got)
	}
}

// TestReleaseIsIdempotent keeps a double release (a deferred call plus a stop
// path) from sending a second request for a lease that is already gone.
func TestReleaseIsIdempotent(t *testing.T) {
	client := &fakeClient{}
	holder := New(client, WithTTL(time.Hour))
	if _, err := holder.Ensure(context.Background(), []string{"build:global"}, holderInput, "delivery"); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	if err := holder.Release(context.Background()); err != nil {
		t.Fatalf("first Release() error = %v", err)
	}
	if err := holder.Release(context.Background()); err != nil {
		t.Fatalf("second Release() error = %v", err)
	}
	if _, _, release, _ := client.counts(); release != 1 {
		t.Fatalf("releases = %d, want exactly one", release)
	}
	if holder.ID() != "" {
		t.Fatalf("ID() = %q after release", holder.ID())
	}
}

// A denied expansion is a normal contention result: the existing keys stay held
// and the caller's pending/retry path can try again.
func TestEnsureExpansionDenialLeavesTheHoldIntact(t *testing.T) {
	client := &fakeClient{}
	holder := New(client, WithTTL(time.Hour))
	if _, err := holder.Ensure(context.Background(), []string{"build:global"}, holderInput, "delivery"); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	client.expandErr = &kudu.DeniedError{Blockers: []kudu.Blocker{{
		Resource: "resource:dev/api/beta", LeaseID: "lse_other",
		ExpiresAt: time.Now().Add(time.Hour),
	}}}
	_, err := holder.EnsureExpanding(context.Background(), []string{"build:global", "resource:dev/api/beta"}, holderInput, "delivery")
	if !errors.Is(err, kudu.ErrDenied) {
		t.Fatalf("error = %v, want the denied expansion", err)
	}
	if got := holder.Keys(); len(got) != 1 || got[0] != "build:global" {
		t.Fatalf("keys after a denied expansion = %v, want the existing hold", got)
	}
}

// A legacy per-step segment still keeps its first locked step's key set: only a
// span walk uses EnsureExpanding.
func TestEnsureRefusesLegacyWidening(t *testing.T) {
	client := &fakeClient{}
	holder := New(client, WithTTL(time.Hour))
	if _, err := holder.Ensure(context.Background(), []string{"build:global"}, holderInput, "delivery"); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	_, err := holder.Ensure(context.Background(), []string{"build:global", "resource:dev/api/beta"}, holderInput, "delivery")
	if !errors.Is(err, ErrWidens) {
		t.Fatalf("error = %v, want ErrWidens", err)
	}
	if got := client.expandCount(); got != 0 {
		t.Fatalf("expands = %d, want none for a legacy segment", got)
	}
}
