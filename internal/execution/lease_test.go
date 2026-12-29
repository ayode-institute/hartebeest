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
	"sync"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/lease"
	"github.com/ayode-institute/kudu"
)

// recordingLease is a lease client that answers granted and remembers what it was
// asked for.
type recordingLease struct {
	mu       sync.Mutex
	acquires []kudu.AcquireRequest
	releases []kudu.ReleaseRequest
}

func (r *recordingLease) Acquire(_ context.Context, req kudu.AcquireRequest) (kudu.Grant, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.acquires = append(r.acquires, req)
	return kudu.Grant{Lease: kudu.Lease{ID: "lse_7"}, Token: "tok"}, nil
}

func (r *recordingLease) Renew(_ context.Context, _ kudu.RenewRequest) (kudu.RenewResult, error) {
	return kudu.RenewResult{}, nil
}

func (r *recordingLease) Release(_ context.Context, req kudu.ReleaseRequest) (kudu.ReleaseResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.releases = append(r.releases, req)
	return kudu.ReleaseResult{}, nil
}

func (r *recordingLease) Shrink(_ context.Context, _ kudu.ShrinkRequest) (kudu.ShrinkResult, error) {
	return kudu.ShrinkResult{}, nil
}

func (r *recordingLease) Expand(_ context.Context, req kudu.ExpandRequest) (kudu.ExpandResult, error) {
	grants := make([]kudu.ResourceGrant, 0, len(req.Resources))
	for _, resource := range req.Resources {
		grants = append(grants, kudu.ResourceGrant{Resource: resource, Fence: 1})
	}
	return kudu.ExpandResult{Lease: kudu.Lease{ID: req.LeaseID, Resources: grants}}, nil
}

// readyLeaseID reads the lease id the fixture's Klipspringer was launched with.
func readyLeaseID(t *testing.T, runDir, step string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(runDir, "steps", step, "ready.json"))
	if err != nil {
		t.Fatalf("read %s ready: %v", step, err)
	}
	var ready struct {
		LeaseID string `json:"leaseId"`
	}
	if err := json.Unmarshal(body, &ready); err != nil {
		t.Fatalf("decode %s ready: %v", step, err)
	}
	return ready.LeaseID
}

func (r *recordingLease) Enqueue(context.Context, kudu.EnqueueRequest) (kudu.EnqueueResult, error) {
	return kudu.EnqueueResult{}, errors.New("recordingLease: queue not configured")
}

func (r *recordingLease) Claim(context.Context, kudu.ClaimRequest) (kudu.ClaimResult, error) {
	return kudu.ClaimResult{}, errors.New("recordingLease: queue not configured")
}

func (r *recordingLease) RenewWait(context.Context, kudu.RenewWaitRequest) (kudu.RenewWaitResult, error) {
	return kudu.RenewWaitResult{}, errors.New("recordingLease: queue not configured")
}

func (r *recordingLease) CancelWait(context.Context, kudu.CancelWaitRequest) (kudu.CancelWaitResult, error) {
	return kudu.CancelWaitResult{}, errors.New("recordingLease: queue not configured")
}

func (r *recordingLease) recorded() ([]kudu.AcquireRequest, []kudu.ReleaseRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]kudu.AcquireRequest(nil), r.acquires...), append([]kudu.ReleaseRequest(nil), r.releases...)
}

// The holder must read the same store the ops-console lease gate reads. A
// Sassaby mount's top level holds only projects, so the fleet's `_leases` lives
// under the reserved `fleet/` container (#8353).
func TestLeaseStoreRootIsTheReservedFleetContainer(t *testing.T) {
	for _, root := range []string{"/srv/sassaby", "/srv/sassaby/"} {
		if got, want := leaseStoreRoot(root), "/srv/sassaby/fleet"; got != want {
			t.Fatalf("leaseStoreRoot(%q) = %q, want %q", root, got, want)
		}
	}
}

// The holder opens <sassaby-root>/fleet through the real call site, not only
// through the helper: a locked step with no injected client must reach the
// opener with the fleet store, which is where the ops-console gate looks.
func TestALockedStepOpensTheFleetLeaseStore(t *testing.T) {
	fixture := newFixtureWithLocks(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}, map[string][]string{"implemented": {"build:global"}})

	opened := ""
	original := openLeaseStore
	openLeaseStore = func(root string) (lease.Client, error) {
		opened = root
		return &recordingLease{}, nil
	}
	t.Cleanup(func() { openLeaseStore = original })

	outcome, err := Run(context.Background(), fixture.options(fixture.planning))
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if outcome.Stopped != "" {
		t.Fatalf("run stopped: %s", outcome.Stopped)
	}
	if want := filepath.Join(fixture.sassaby, "fleet"); opened != want {
		t.Fatalf("opened lease store %q, want %q", opened, want)
	}
}

// TestALockedStepRunsUnderALeaseAndGivesItBack is the contract the protected
// services rely on: the step's launch carries the lease id in its environment,
// the lease is taken once for the segment, and the route gives it back however
// it ends.
func TestALockedStepRunsUnderALeaseAndGivesItBack(t *testing.T) {
	fixture := newFixtureWithLocks(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}, map[string][]string{"implemented": {"build:global", "resource:zone/alpha"}})

	client := &recordingLease{}
	options := fixture.options(fixture.planning)
	options.LeaseClient = client
	outcome, err := Run(context.Background(), options)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if outcome.Stopped != "" {
		t.Fatalf("run stopped: %s", outcome.Stopped)
	}

	acquires, releases := client.recorded()
	if len(acquires) != 1 {
		t.Fatalf("acquires = %d, want exactly one for the segment", len(acquires))
	}
	if got := acquires[0].Resources; len(got) != 2 || got[0] != "build:global" || got[1] != "resource:zone/alpha" {
		t.Fatalf("acquired resources = %v, want the step's own sorted keys", got)
	}

	// The fake Klipspringer records the lease id it was launched with, so this
	// reads the environment the step actually got, not one we assumed.
	if got := readyLeaseID(t, outcome.RunDir, "implemented-1"); got != "lse_7" {
		t.Fatalf("the locked step was launched with lease id %q, want lse_7", got)
	}
	if got := readyLeaseID(t, outcome.RunDir, "selected-1"); got != "" {
		t.Fatalf("an unlocked step was launched with lease id %q, want none", got)
	}

	if len(releases) != 1 || releases[0].LeaseID != "lse_7" {
		t.Fatalf("releases = %+v, want one release of lse_7", releases)
	}
}
