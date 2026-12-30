// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ayode-institute/kudu"
)

// A resume at a state inside a span must reacquire the span's lease. The
// in-memory schedule is gone; the journal's completed and routed rows are what
// reconstruct it.
func TestResumeInsideASpanAcquiresTheLease(t *testing.T) {
	client := &recordingLease{}
	fixture := newFixtureWithSpans(t, []string{
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}, []map[string]any{{
		"fromNode": "selected", "throughNode": "implemented", "leases": []string{"build:global"},
	}})
	options := fixture.options(fixture.planning)
	options.LeaseClient = client

	runDir := filepath.Dir(fixture.planning)
	planning, err := loadPlanning(runDir)
	if err != nil {
		t.Fatal(err)
	}
	selectedArtifact := filepath.Join(fixture.target, "artifact-selected.json")
	body, err := os.ReadFile(selectedArtifact)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	journal, err := OpenJournal(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Append(Entry{
		RunID: planning.RunID, StepID: "selected-1", State: "selected", Agent: "router",
		Outcome: "completed",
		Evidence: []EvidenceRecord{{
			Name: "work.selected", Artifact: selectedArtifact,
			SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(body)),
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := journal.Append(Entry{
		RunID: planning.RunID, State: "selected",
		FromState: "selected", ToState: "implemented", Outcome: "routed",
	}); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}

	outcome, err := Run(context.Background(), options)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if outcome.Stopped != "" {
		t.Fatalf("run stopped at %s", outcome.Stopped)
	}
	acquires, releases := client.recorded()
	if len(acquires) != 1 {
		t.Fatalf("acquisitions = %d, want the resumed step's lease", len(acquires))
	}
	if got := acquires[0].Resources; len(got) != 1 || got[0] != "build:global" {
		t.Fatalf("acquired resources = %v, want the open span's key", got)
	}
	if len(releases) != 1 || releases[0].LeaseID != "lse_7" {
		t.Fatalf("releases = %+v, want the resumed lease released", releases)
	}
}

// Leaving the span releases the lease before the next unleased step, even when
// that step needs no replacement keys.
func TestSpanExitReleasesTheLeaseBeforeAnUnleasedStep(t *testing.T) {
	client := &recordingLease{}
	fixture := newFixtureWithSpans(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}, []map[string]any{{
		"fromNode": "selected", "throughNode": "implemented", "leases": []string{"build:global"},
	}})
	options := fixture.options(fixture.planning)
	options.LeaseClient = client
	outcome, err := Run(context.Background(), options)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if outcome.Stopped != "" {
		t.Fatalf("run stopped at %s", outcome.Stopped)
	}
	acquires, releases := client.recorded()
	if len(acquires) != 1 || len(releases) != 1 {
		t.Fatalf("acquires/releases = %d/%d, want one of each", len(acquires), len(releases))
	}
	if got := readyLeaseID(t, outcome.RunDir, "closed-1"); got != "" {
		t.Fatalf("the unleased step was launched with lease %q", got)
	}
	journal, err := OpenJournal(filepath.Join(outcome.RunDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	found := false
	for _, entry := range journal.Entries() {
		if entry.Outcome == "lease-release" && strings.Contains(entry.Reason, "released lse_7") {
			found = true
		}
	}
	if !found {
		t.Fatalf("span-exit release is not journaled: %+v", journal.Entries())
	}
}

// exitWhen outsideStates releases the lease when execution enters a rework
// state, even though the span's throughNode is still reachable on the route.
func TestSpanOutsideStatesReleasesTheLeaseBeforeAnExcludedState(t *testing.T) {
	client := &recordingLease{}
	fixture := newFixtureWithSpans(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}, []map[string]any{{
		"fromNode": "selected", "throughNode": "closed", "leases": []string{"build:global"},
		"exitWhen": map[string]any{"outsideStates": []string{"selected", "closed"}},
	}})
	options := fixture.options(fixture.planning)
	options.LeaseClient = client
	outcome, err := Run(context.Background(), options)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if outcome.Stopped != "" {
		t.Fatalf("run stopped at %s", outcome.Stopped)
	}
	acquires, releases := client.recorded()
	if len(acquires) != 1 || len(releases) != 1 {
		t.Fatalf("acquires/releases = %d/%d, want one of each", len(acquires), len(releases))
	}
	if got := readyLeaseID(t, outcome.RunDir, "selected-1"); got == "" {
		t.Fatal("selected-1 was launched without the open span's lease")
	}
	if got := readyLeaseID(t, outcome.RunDir, "implemented-1"); got != "" {
		t.Fatalf("implemented-1 (outsideStates excluded) was launched with lease %q", got)
	}
	if got := readyLeaseID(t, outcome.RunDir, "closed-1"); got != "" {
		t.Fatalf("closed-1 was launched with lease %q after the span closed", got)
	}
}

// A SIGINT or SIGTERM is a stop, not an abort: the run must return through its
// A SIGINT or SIGTERM is a stop, not an abort: the run must return through its
// cleanup path, release the lease it holds, and journal the release with the
// lease id before the process would exit.
func TestSignalReleasesTheLeaseAndJournalsIt(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			testSignalRelease(t, sig)
		})
	}
}

func testSignalRelease(t *testing.T, sig syscall.Signal) {
	t.Helper()
	client := &signalingLease{recordingLease: &recordingLease{}, acquired: make(chan struct{})}
	fixture := newFixtureWithSpans(t, nil, []map[string]any{{
		"atNode": "selected", "leases": []string{"build:global"},
	}})
	// Replace the reply server with one that holds the first request open. The
	// run is then inside a live step, holding the lease, when the signal arrives.
	requested := make(chan struct{}, 1)
	fixture.server.Close()
	fixture.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		select {
		case requested <- struct{}{}:
		default:
		}
		<-request.Context().Done()
	}))
	t.Cleanup(fixture.server.Close)

	options := fixture.options(fixture.planning)
	options.LeaseClient = client
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = Run(ctx, options)
	}()
	for _, wait := range []struct {
		name string
		ch   <-chan struct{}
	}{
		{"lease acquisition", client.acquired},
		{"live step request", requested},
	} {
		select {
		case <-wait.ch:
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for %s", wait.name)
		}
	}
	if err := syscall.Kill(os.Getpid(), sig); err != nil {
		t.Fatalf("send %s: %v", sig, err)
	}
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatalf("Run did not return after %s", sig)
	}
	_, releases := client.recorded()
	if len(releases) != 1 || releases[0].LeaseID != "lse_7" {
		t.Fatalf("releases = %+v, want the signaled run's lease released", releases)
	}
	journal, err := OpenJournal(filepath.Join(filepath.Dir(fixture.planning), "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	for _, entry := range journal.Entries() {
		if entry.Outcome == "lease-release" {
			if !strings.Contains(entry.Reason, "released lse_7") || !strings.Contains(entry.Reason, "build:global") {
				t.Fatalf("release row = %+v, want the lease id and key", entry)
			}
			return
		}
	}
	t.Fatalf("journal has no lease-release row: %+v", journal.Entries())
}

// A failed release is not hidden by process exit: the journal says the hold was
// not confirmed, so the next reader does not mistake a stop for a returned lease.
func TestFailedReleaseIsJournaled(t *testing.T) {
	fixture := newFixtureWithSpans(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}, []map[string]any{{
		"atNode": "closed", "leases": []string{"build:global"},
	}})
	client := &failingReleaseLease{recordingLease: &recordingLease{}}
	options := fixture.options(fixture.planning)
	options.LeaseClient = client
	if _, err := Run(context.Background(), options); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	journal, err := OpenJournal(filepath.Join(filepath.Dir(fixture.planning), "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	for _, entry := range journal.Entries() {
		if entry.Outcome == "lease-release" {
			if !strings.Contains(entry.Reason, "failed") || !strings.Contains(entry.Reason, "lse_7") {
				t.Fatalf("release row = %+v, want the failed release", entry)
			}
			return
		}
	}
	t.Fatalf("journal has no lease-release row: %+v", journal.Entries())
}

// signalingLease reports the first acquisition so a test can cancel the run while
// the lease is held.
type signalingLease struct {
	*recordingLease
	acquired chan struct{}
	once     sync.Once
}

func (s *signalingLease) Acquire(ctx context.Context, req kudu.AcquireRequest) (kudu.Grant, error) {
	s.once.Do(func() { close(s.acquired) })
	return s.recordingLease.Acquire(ctx, req)
}

// failingReleaseLease grants normally and refuses to release, the failure a TTL
// has to cover.
type failingReleaseLease struct {
	*recordingLease
}

func (f *failingReleaseLease) Release(context.Context, kudu.ReleaseRequest) (kudu.ReleaseResult, error) {
	return kudu.ReleaseResult{}, errors.New("release refused")
}
