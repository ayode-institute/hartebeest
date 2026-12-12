// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package lease holds a Kudu lease for one locked segment of a route.
//
// A route's locked segment is a contiguous run of steps, and the lease must be
// taken once for it: a per-step lease would hand the resource to another route
// in the gap it exists to prevent. The first locked step's key set is therefore
// authoritative, and a later step that names a key outside it is a plan defect
// rather than a silent widening — growing the set needs a second acquisition,
// and a route holding two leases has no single id to hand a protected service.
//
// The token never leaves this package's process held in memory: callers publish
// the lease id, and the token is used only for renew, shrink and release.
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
}

var (
	// ErrWidens reports a step naming a key outside the held segment. It is a
	// plan defect: the segment's keys are declared by its first locked step.
	ErrWidens = errors.New("lease: the step widens the segment's key set")
	// ErrLost reports that the hold is gone — expired, released elsewhere, or
	// refused by the store — so the route must stop rather than keep working
	// under a lease it no longer has.
	ErrLost = errors.New("lease: the hold was lost")
	// ErrNoKeys reports a locked step that names no key.
	ErrNoKeys = errors.New("lease: a locked step must name at least one key")
)

// DefaultTTL is the lifetime a lease is taken with. The holder renews at a third
// of it, so two missed renewals still leave a third of the TTL as margin.
const DefaultTTL = 15 * time.Minute

// Holder acquires one lease for one segment and keeps it alive.
type Holder struct {
	client Client
	ttl    time.Duration
	now    func() time.Time
	logf   func(format string, args ...any)

	mu    sync.Mutex
	id    string
	token string
	keys  []string
	lost  error

	stopRenew chan struct{}
	renewDone chan struct{}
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

// New returns a holder that has not yet acquired anything.
func New(client Client, options ...Option) *Holder {
	holder := &Holder{client: client, ttl: DefaultTTL, now: time.Now, logf: func(string, ...any) {}}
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

// Ensure acquires the segment's lease on first use and returns its id. The same
// id is returned for every later step whose keys are within the held set.
func (h *Holder) Ensure(ctx context.Context, keys []string, holder kudu.HolderInput, purpose string) (string, error) {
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
		id := h.id
		missing := outside(normalized, h.keys)
		h.mu.Unlock()
		if len(missing) > 0 {
			return "", fmt.Errorf("%w: %s not in the held set %v", ErrWidens, strings.Join(missing, ", "), h.keys)
		}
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

	h.mu.Lock()
	h.id = grant.Lease.ID
	h.token = grant.Token
	h.keys = normalized
	h.stopRenew = make(chan struct{})
	h.renewDone = make(chan struct{})
	stopRenew, renewDone := h.stopRenew, h.renewDone
	h.mu.Unlock()

	h.logf("lease %s held for %v, ttl %s", grant.Lease.ID, normalized, h.ttl)
	go h.renew(stopRenew, renewDone)
	return grant.Lease.ID, nil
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
	if _, err := h.client.Shrink(ctx, kudu.ShrinkRequest{LeaseID: id, Token: token, Resources: drop}); err != nil {
		return fmt.Errorf("lease: shrink %s: %w", id, err)
	}
	h.mu.Lock()
	h.keys = subtract(h.keys, drop)
	remaining := append([]string(nil), h.keys...)
	h.mu.Unlock()
	h.logf("lease %s shrank by %v, holding %v", id, drop, remaining)
	return nil
}

// Release ends the hold and stops the renewer. It is safe to call twice and when
// nothing is held.
func (h *Holder) Release(ctx context.Context) error {
	h.mu.Lock()
	id, token := h.id, h.token
	h.id, h.token, h.keys = "", "", nil
	stopRenew, renewDone := h.stopRenew, h.renewDone
	h.stopRenew, h.renewDone = nil, nil
	h.mu.Unlock()
	if stopRenew != nil {
		close(stopRenew)
		<-renewDone
	}
	if id == "" {
		return nil
	}
	if _, err := h.client.Release(ctx, kudu.ReleaseRequest{LeaseID: id, Token: token}); err != nil && !errors.Is(err, kudu.ErrLeaseNotFound) && !errors.Is(err, kudu.ErrLeaseExpired) {
		return fmt.Errorf("lease: release %s: %w", id, err)
	}
	h.logf("lease %s released", id)
	return nil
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
		_, err := h.client.Renew(ctx, kudu.RenewRequest{LeaseID: id, Token: token, TTL: h.ttl})
		cancel()
		if err == nil {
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
