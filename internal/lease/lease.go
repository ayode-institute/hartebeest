// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package lease holds a Kudu lease for one locked segment of a route.
//
// A route's locked segment is a contiguous run of steps, and the lease must be
// taken once for it: a per-step lease would hand the resource to another route
// in the gap it exists to prevent. A legacy segment keeps its first locked
// step's key set authoritative. A span walk may definitively leave and later
// re-enter a span; its re-entered keys are added to the existing lease with an
// atomic Expand, so the grants of spans still open stay held. If a sibling holds
// an added key the expansion is denied and the caller waits, rather than
// releasing the keys the route still needs and racing a re-acquire.
//
// The token never leaves this package's process held in memory: callers publish
// the lease id, and the token is used only for renew, shrink, expand and release.
package lease

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ayode-institute/kudu"
)

// Client is the slice of Kudu's client a holder needs. A *kudu.Client satisfies
// it, and a test can supply its own.
type Client interface {
	Acquire(ctx context.Context, req kudu.AcquireRequest) (kudu.Grant, error)
	Renew(ctx context.Context, req kudu.RenewRequest) (kudu.RenewResult, error)
	Release(ctx context.Context, req kudu.ReleaseRequest) (kudu.ReleaseResult, error)
	Shrink(ctx context.Context, req kudu.ShrinkRequest) (kudu.ShrinkResult, error)
	Expand(ctx context.Context, req kudu.ExpandRequest) (kudu.ExpandResult, error)
	Enqueue(ctx context.Context, req kudu.EnqueueRequest) (kudu.EnqueueResult, error)
	Claim(ctx context.Context, req kudu.ClaimRequest) (kudu.ClaimResult, error)
	RenewWait(ctx context.Context, req kudu.RenewWaitRequest) (kudu.RenewWaitResult, error)
	CancelWait(ctx context.Context, req kudu.CancelWaitRequest) (kudu.CancelWaitResult, error)
}

var (
	// ErrLost reports that the hold is gone — expired, released elsewhere, or
	// refused by the store — so the route must stop rather than keep working
	// under a lease it no longer has.
	ErrLost = errors.New("lease: the hold was lost")
	// ErrWidens reports a legacy locked step naming a key outside the segment's
	// set. A span re-enters through EnsureExpanding; a legacy per-step segment
	// keeps its first step's set authoritative.
	ErrWidens = errors.New("lease: the step widens the segment's key set")
	// ErrNoKeys reports a locked step that names no key.
	ErrNoKeys = errors.New("lease: a locked step must name at least one key")
)

// DefaultTTL is the lifetime a lease is taken with. The holder renews at a third
// of it, so two missed renewals still leave a third of the TTL as margin.
const DefaultTTL = 15 * time.Minute

// Snapshot is what a holder currently holds, as a reader may publish it. The
// token never appears: callers publish the lease id, the keys and the timing.
type Snapshot struct {
	ID         string
	Keys       []string
	AcquiredAt time.Time
	ExpiresAt  time.Time
}

// Holder acquires one lease for one segment and keeps it alive.
type Holder struct {
	client   Client
	ttl      time.Duration
	now      func() time.Time
	logf     func(format string, args ...any)
	observer func(Snapshot)

	mu         sync.Mutex
	id         string
	token      string
	keys       []string
	acquiredAt time.Time
	expiresAt  time.Time
	lost       error

	stopRenew chan struct{}
	renewDone chan struct{}

	tickets map[string]*queueTicket
}

// Option configures a holder.
type Option func(*Holder)

// WithTTL sets the lease lifetime.
func WithTTL(ttl time.Duration) Option {
	return func(h *Holder) {
		if ttl > 0 {
			h.ttl = ttl
		}
	}
}

// WithClock replaces the clock, for tests.
func WithClock(now func() time.Time) Option {
	return func(h *Holder) {
		if now != nil {
			h.now = now
		}
	}
}

// WithLogger records what the holder does, so a run can say why it held what it
// held.
func WithLogger(logf func(format string, args ...any)) Option {
	return func(h *Holder) {
		if logf != nil {
			h.logf = logf
		}
	}
}

// WithObserver is called with the holder's snapshot whenever the hold changes:
// acquired, shrunk, renewed or released. It runs outside the holder's lock, so
// the observer may do I/O; a slow observer delays the operation that published
// the snapshot (and the renewer), never the holder's own lock.
func WithObserver(observer func(Snapshot)) Option {
	return func(h *Holder) {
		if observer != nil {
			h.observer = observer
		}
	}
}

// notify publishes the current snapshot. It copies under the lock and calls the
// observer after releasing it.
func (h *Holder) notify() {
	h.mu.Lock()
	snapshot := Snapshot{
		ID:         h.id,
		Keys:       append([]string(nil), h.keys...),
		AcquiredAt: h.acquiredAt,
		ExpiresAt:  h.expiresAt,
	}
	observer := h.observer
	h.mu.Unlock()
	if observer != nil {
		observer(snapshot)
	}
}

// New returns a holder that has not yet acquired anything.
func New(client Client, options ...Option) *Holder {
	holder := &Holder{
		client: client, ttl: DefaultTTL, now: time.Now, logf: func(string, ...any) {},
		tickets: map[string]*queueTicket{},
	}
	for _, option := range options {
		option(holder)
	}
	return holder
}

// Keys returns the keys this holder is responsible for, sorted.
func (h *Holder) Keys() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.keys...)
}

// ID returns the held lease id, empty when nothing is held.
func (h *Holder) ID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.id
}

// Lost reports why the hold is gone, nil while it stands.
func (h *Holder) Lost() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lost
}

// Snapshot returns what the holder currently holds. A released or unacquired
// holder returns an empty snapshot.
func (h *Holder) Snapshot() Snapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	return Snapshot{
		ID:         h.id,
		Keys:       append([]string(nil), h.keys...),
		AcquiredAt: h.acquiredAt,
		ExpiresAt:  h.expiresAt,
	}
}

// Ensure acquires the segment's lease on first use and returns its id. The same
// id is returned for every later step whose keys are within the held set; a key
// outside it is refused with ErrWidens. This is the legacy per-step lock
// contract, where a segment's first locked step is authoritative.
func (h *Holder) Ensure(ctx context.Context, keys []string, holder kudu.HolderInput, purpose string) (string, error) {
	return h.ensure(ctx, keys, holder, purpose, false)
}

// EnsureExpanding is Ensure for a lease-span walk. A span can be definitively
// left and later re-entered; the re-entered keys are added to the existing lease
// with an atomic Expand, so the grants of spans that are still open stay held.
func (h *Holder) EnsureExpanding(ctx context.Context, keys []string, holder kudu.HolderInput, purpose string) (string, error) {
	return h.ensure(ctx, keys, holder, purpose, true)
}

func (h *Holder) ensure(ctx context.Context, keys []string, holder kudu.HolderInput, purpose string, expand bool) (string, error) {
	normalized, err := normalize(keys)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	if h.lost != nil {
		lost := h.lost
		h.mu.Unlock()
		return "", lost
	}
	if h.id != "" {
		id, token := h.id, h.token
		missing := outside(normalized, h.keys)
		h.mu.Unlock()
		if len(missing) == 0 {
			return id, nil
		}
		if !expand {
			return "", fmt.Errorf("%w: %s not in the held set %v", ErrWidens, strings.Join(missing, ", "), h.keys)
		}
		// A span was re-entered after a definitive exit and needs a key the current
		// lease does not hold. Expand under the same id; the existing grants stay
		// held, so the spans still open do not lose their keys.
		expanded, err := h.client.Expand(ctx, kudu.ExpandRequest{LeaseID: id, Token: token, Resources: missing})
		if err != nil {
			return "", fmt.Errorf("lease: expand %v: %w", missing, err)
		}
		h.mu.Lock()
		if h.id == id {
			h.keys = unionKeys(h.keys, grantNames(expanded.Lease.Resources))
			if !expanded.Lease.ExpiresAt.IsZero() {
				h.expiresAt = expanded.Lease.ExpiresAt
			}
		}
		h.mu.Unlock()
		h.notify()
		return id, nil
	}
	h.mu.Unlock()

	grant, err := h.client.Acquire(ctx, kudu.AcquireRequest{
		Resources:   normalized,
		TTL:         h.ttl,
		Holder:      holder,
		Purpose:     purpose,
		RequestedAt: h.now().UTC(),
	})
	if err != nil {
		return "", fmt.Errorf("lease: acquire %v: %w", normalized, err)
	}

	h.adoptGrant(grant, normalized)
	return grant.Lease.ID, nil
}

// adoptGrant publishes a newly granted lease and starts its renewer.
func (h *Holder) adoptGrant(grant kudu.Grant, keys []string) {
	h.mu.Lock()
	h.id = grant.Lease.ID
	h.token = grant.Token
	h.keys = append([]string(nil), keys...)
	h.acquiredAt = grant.Lease.AcquiredAt
	if h.acquiredAt.IsZero() {
		h.acquiredAt = h.now().UTC()
	}
	h.expiresAt = grant.Lease.ExpiresAt
	h.stopRenew = make(chan struct{})
	h.renewDone = make(chan struct{})
	stopRenew, renewDone := h.stopRenew, h.renewDone
	h.mu.Unlock()

	h.logf("lease %s held for %v, ttl %s", grant.Lease.ID, keys, h.ttl)
	h.notify()
	go h.renew(stopRenew, renewDone)
}

// Shrink drops keys from the held set, for a plan whose segment finishes with
// one of its resources (a build's global slot, say) while the rest continues.
func (h *Holder) Shrink(ctx context.Context, keys []string) error {
	drop, err := normalize(keys)
	if err != nil {
		return err
	}
	h.mu.Lock()
	id, token := h.id, h.token
	held := append([]string(nil), h.keys...)
	lost := h.lost
	h.mu.Unlock()
	if lost != nil {
		return lost
	}
	if id == "" {
		return fmt.Errorf("lease: nothing is held to shrink")
	}
	if missing := outside(drop, held); len(missing) > 0 {
		return fmt.Errorf("lease: cannot shrink %s: not held", strings.Join(missing, ", "))
	}
	result, err := h.client.Shrink(ctx, kudu.ShrinkRequest{LeaseID: id, Token: token, Resources: drop})
	if err != nil {
		return fmt.Errorf("lease: shrink %s: %w", id, err)
	}
	if result.Released {
		h.mu.Lock()
		stopRenew, renewDone := h.stopRenew, h.renewDone
		h.stopRenew, h.renewDone = nil, nil
		h.id, h.token, h.keys = "", "", nil
		h.acquiredAt, h.expiresAt = time.Time{}, time.Time{}
		h.mu.Unlock()
		if stopRenew != nil {
			close(stopRenew)
			<-renewDone
		}
		h.logf("lease %s released by shrinking its last key", id)
		h.notify()
		return nil
	}
	h.mu.Lock()
	h.keys = subtract(h.keys, drop)
	if result.Lease != nil {
		h.expiresAt = result.Lease.ExpiresAt
	}
	remaining := append([]string(nil), h.keys...)
	h.mu.Unlock()
	h.logf("lease %s shrank by %v, holding %v", id, drop, remaining)
	h.notify()
	return nil
}

// Release ends the hold and stops the renewer. It is safe to call twice and when
// nothing is held.
func (h *Holder) Release(ctx context.Context) error {
	h.mu.Lock()
	id, token := h.id, h.token
	stopRenew, renewDone := h.stopRenew, h.renewDone
	h.stopRenew, h.renewDone = nil, nil
	tickets := h.takeTicketsLocked()
	h.mu.Unlock()
	if stopRenew != nil {
		close(stopRenew)
		<-renewDone
	}
	cancelErr := h.cancelTickets(ctx, tickets)
	if id == "" {
		h.notify()
		return cancelErr
	}
	// The hold is still published until the store confirms the release: a reader
	// must not show "none" while the lease still prevents a sibling. The renewer
	// has stopped, so a failed release is a hold that will expire rather than one
	// that is still kept alive.
	if _, err := h.client.Release(ctx, kudu.ReleaseRequest{LeaseID: id, Token: token}); err != nil && !errors.Is(err, kudu.ErrLeaseNotFound) && !errors.Is(err, kudu.ErrLeaseExpired) {
		return fmt.Errorf("lease: release %s: %w", id, err)
	}
	h.mu.Lock()
	h.id, h.token, h.keys = "", "", nil
	h.acquiredAt, h.expiresAt = time.Time{}, time.Time{}
	h.mu.Unlock()
	h.notify()
	h.logf("lease %s released", id)
	return cancelErr
}

// renew extends the lease at a third of its TTL until the hold is released or
// lost. A failed renewal is a lost hold: the route must stop rather than keep
// working under a lease the store no longer recognises.
func (h *Holder) renew(stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	interval := h.ttl / 3
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
		h.mu.Lock()
		id, token := h.id, h.token
		h.mu.Unlock()
		if id == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), interval)
		result, err := h.client.Renew(ctx, kudu.RenewRequest{LeaseID: id, Token: token, TTL: h.ttl})
		cancel()
		if err == nil {
			if !result.Lease.ExpiresAt.IsZero() {
				h.mu.Lock()
				if h.id == id {
					h.expiresAt = result.Lease.ExpiresAt
				}
				h.mu.Unlock()
				h.notify()
			}
			continue
		}
		h.mu.Lock()
		if h.lost == nil {
			h.lost = fmt.Errorf("%w: renew of %s: %v", ErrLost, id, err)
		}
		h.mu.Unlock()
		h.logf("lease %s lost: %v", id, err)
		return
	}
}

// unionKeys returns the sorted union of two key sets.
func unionKeys(a, b []string) []string {
	seen := make(map[string]bool, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, key := range list {
			if !seen[key] {
				seen[key] = true
				out = append(out, key)
			}
		}
	}
	sort.Strings(out)
	return out
}

// grantNames returns the resource names of a lease grant set, sorted.
func grantNames(grants []kudu.ResourceGrant) []string {
	names := make([]string, 0, len(grants))
	for _, grant := range grants {
		names = append(names, grant.Resource)
	}
	sort.Strings(names)
	return names
}

// normalize trims, dedupes and sorts the keys a step declares.
func normalize(keys []string) ([]string, error) {
	seen := make(map[string]struct{}, len(keys))
	normalized := make([]string, 0, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		normalized = append(normalized, key)
	}
	if len(normalized) == 0 {
		return nil, ErrNoKeys
	}
	sort.Strings(normalized)
	return normalized, nil
}

// outside returns the wanted keys the held set does not contain.
func outside(wanted, held []string) []string {
	have := make(map[string]struct{}, len(held))
	for _, key := range held {
		have[key] = struct{}{}
	}
	var missing []string
	for _, key := range wanted {
		if _, ok := have[key]; !ok {
			missing = append(missing, key)
		}
	}
	return missing
}

func subtract(held, drop []string) []string {
	gone := make(map[string]struct{}, len(drop))
	for _, key := range drop {
		gone[key] = struct{}{}
	}
	remaining := make([]string, 0, len(held))
	for _, key := range held {
		if _, ok := gone[key]; !ok {
			remaining = append(remaining, key)
		}
	}
	return remaining
}
