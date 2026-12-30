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
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/lease"
	"github.com/ayode-institute/hartebeest/internal/route"
	"github.com/ayode-institute/kudu"
)

type scriptedTicket struct {
	keys      []string
	token     string
	position  int
	expiresAt time.Time
}

type scriptedLease struct {
	mu       sync.Mutex
	acquires [][]string
	held     []string
	acquire  func(req kudu.AcquireRequest) (kudu.Grant, error)
	tickets  map[string]*scriptedTicket
	nextID   int
	cancels  []kudu.CancelWaitRequest
	claims   []kudu.ClaimRequest
}

func grantLease() kudu.Grant {
	return kudu.Grant{Lease: kudu.Lease{ID: "lse_choice", ExpiresAt: time.Now().Add(time.Hour)}, Token: "tok"}
}

func (s *scriptedLease) Acquire(_ context.Context, req kudu.AcquireRequest) (kudu.Grant, error) {
	s.mu.Lock()
	s.acquires = append(s.acquires, append([]string(nil), req.Resources...))
	callback := s.acquire
	s.mu.Unlock()
	if callback != nil {
		if grant, err := callback(req); err != nil {
			return grant, err
		}
	}
	s.mu.Lock()
	s.held = append([]string(nil), req.Resources...)
	s.mu.Unlock()
	return grantLease(), nil
}

func (s *scriptedLease) Renew(context.Context, kudu.RenewRequest) (kudu.RenewResult, error) {
	return kudu.RenewResult{}, nil
}

func (s *scriptedLease) Enqueue(_ context.Context, req kudu.EnqueueRequest) (kudu.EnqueueResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tickets == nil {
		s.tickets = map[string]*scriptedTicket{}
	}
	s.nextID++
	id := "tkt_" + string(rune('0'+s.nextID))
	token := "qtok_" + string(rune('0'+s.nextID))
	expires := time.Now().Add(req.WaitTTL)
	s.tickets[id] = &scriptedTicket{
		keys: append([]string(nil), req.Resources...), token: token, position: s.nextID, expiresAt: expires,
	}
	view := kudu.WaitTicketView{
		WaitTicket: kudu.WaitTicket{ID: id, ExpiresAt: expires},
		Position:   s.nextID,
	}
	return kudu.EnqueueResult{Ticket: view, Token: token}, nil
}

func (s *scriptedLease) Claim(_ context.Context, req kudu.ClaimRequest) (kudu.ClaimResult, error) {
	s.mu.Lock()
	ticket := s.tickets[req.TicketID]
	if ticket == nil || ticket.token != req.Token {
		s.mu.Unlock()
		return kudu.ClaimResult{}, kudu.ErrWaitNotFound
	}
	keys := append([]string(nil), ticket.keys...)
	s.claims = append(s.claims, req)
	s.acquires = append(s.acquires, append([]string(nil), keys...))
	callback := s.acquire
	s.mu.Unlock()
	view := func() kudu.WaitTicketView {
		return kudu.WaitTicketView{WaitTicket: kudu.WaitTicket{ID: req.TicketID, ExpiresAt: ticket.expiresAt}, Position: ticket.position}
	}
	if callback != nil {
		grant, err := callback(kudu.AcquireRequest{Resources: append([]string(nil), keys...)})
		if err != nil {
			var denied *kudu.DeniedError
			if errors.As(err, &denied) {
				return kudu.ClaimResult{Ticket: ptrTicket(view()), Blockers: denied.Blockers}, nil
			}
			var queueErr *kudu.QueueRequiredError
			if errors.As(err, &queueErr) {
				return kudu.ClaimResult{Ticket: ptrTicket(view()), WaitersAhead: len(queueErr.Waiters)}, nil
			}
			return kudu.ClaimResult{}, err
		}
		s.mu.Lock()
		s.held = append([]string(nil), keys...)
		delete(s.tickets, req.TicketID)
		s.mu.Unlock()
		lease := grant.Lease
		return kudu.ClaimResult{Granted: true, Lease: &lease, Token: grant.Token}, nil
	}
	s.mu.Lock()
	s.held = append([]string(nil), keys...)
	delete(s.tickets, req.TicketID)
	s.mu.Unlock()
	lease := grantLease().Lease
	return kudu.ClaimResult{Granted: true, Lease: &lease, Token: "tok"}, nil
}

func ptrTicket(view kudu.WaitTicketView) *kudu.WaitTicketView { return &view }

func (s *scriptedLease) RenewWait(_ context.Context, req kudu.RenewWaitRequest) (kudu.RenewWaitResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ticket := s.tickets[req.TicketID]
	if ticket == nil || ticket.token != req.Token {
		return kudu.RenewWaitResult{}, kudu.ErrWaitNotFound
	}
	ticket.expiresAt = time.Now().Add(req.TTL)
	view := kudu.WaitTicketView{WaitTicket: kudu.WaitTicket{ID: req.TicketID, ExpiresAt: ticket.expiresAt}, Position: ticket.position}
	return kudu.RenewWaitResult{Ticket: view}, nil
}

func (s *scriptedLease) CancelWait(_ context.Context, req kudu.CancelWaitRequest) (kudu.CancelWaitResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancels = append(s.cancels, req)
	if ticket := s.tickets[req.TicketID]; ticket != nil && ticket.token == req.Token {
		delete(s.tickets, req.TicketID)
		return kudu.CancelWaitResult{}, nil
	}
	return kudu.CancelWaitResult{}, kudu.ErrWaitNotFound
}

func (s *scriptedLease) Release(context.Context, kudu.ReleaseRequest) (kudu.ReleaseResult, error) {
	s.mu.Lock()
	s.held = nil
	s.mu.Unlock()
	return kudu.ReleaseResult{}, nil
}

func (s *scriptedLease) Shrink(_ context.Context, req kudu.ShrinkRequest) (kudu.ShrinkResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	drop := map[string]bool{}
	for _, resource := range req.Resources {
		drop[resource] = true
	}
	var remaining []string
	for _, resource := range s.held {
		if !drop[resource] {
			remaining = append(remaining, resource)
		}
	}
	s.held = remaining
	if len(remaining) == 0 {
		return kudu.ShrinkResult{Released: true}, nil
	}
	var grants []kudu.ResourceGrant
	for _, resource := range remaining {
		grants = append(grants, kudu.ResourceGrant{Resource: resource, Fence: 1})
	}
	return kudu.ShrinkResult{Lease: &kudu.Lease{ID: req.LeaseID, Resources: grants}}, nil
}

func (s *scriptedLease) Expand(_ context.Context, req kudu.ExpandRequest) (kudu.ExpandResult, error) {
	s.mu.Lock()
	s.held = append(s.held, req.Resources...)
	s.mu.Unlock()
	grants := make([]kudu.ResourceGrant, 0, len(req.Resources))
	for _, resource := range req.Resources {
		grants = append(grants, kudu.ResourceGrant{Resource: resource, Fence: 1})
	}
	return kudu.ExpandResult{Lease: kudu.Lease{ID: req.LeaseID, Resources: grants}}, nil
}

func (s *scriptedLease) recorded() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([][]string, len(s.acquires))
	for i := range s.acquires {
		out[i] = append([]string(nil), s.acquires[i]...)
	}
	return out
}

func deniedBy(resources ...string) error {
	var blockers []kudu.Blocker
	for _, resource := range resources {
		blockers = append(blockers, kudu.Blocker{
			Resource: resource, LeaseID: "lse_other",
			Holder:    kudu.Holder{Producer: "hartebeest", Run: "run-other"},
			ExpiresAt: time.Now().Add(time.Hour),
		})
	}
	return &kudu.DeniedError{Blockers: blockers}
}

// planRouteWithChoiceDocument plans one route adding both nodeLeases and
// leaseChoices to the standard fixture document.
func planRouteWithChoiceDocument(t *testing.T, fixture *runFixture, spans []map[string]any, choices []map[string]any) string {
	t.Helper()
	document := routeDocumentWithSpans(t, fixture.machine, spans)
	var object map[string]any
	if err := json.Unmarshal(document, &object); err != nil {
		t.Fatal(err)
	}
	if len(choices) > 0 {
		object["leaseChoices"] = choices
	}
	encoded, err := json.MarshalIndent(object, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return planRouteWithDocument(t, fixture, encoded)
}

func newChoiceFixture(t *testing.T, replies []string, spans, choices []map[string]any) *runFixture {
	t.Helper()
	fixture := newFixtureWithLockedSteps(t, replies, "", nil)
	addAgentLeases(t, fixture.config, map[string][]string{
		"router":      {"*"},
		"implementer": {"*"},
	})
	fixture.planning = planRouteWithChoiceDocument(t, fixture, spans, choices)
	return fixture
}

func choiceSetDocument(name string, options ...map[string]any) map[string]any {
	return map[string]any{"name": name, "options": options}
}

func choiceOptionDocument(name string, keys ...string) map[string]any {
	return map[string]any{"name": name, "leases": keys}
}

func readyLeaseChoices(t *testing.T, runDir, step string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(runDir, "steps", step, "ready.json"))
	if err != nil {
		t.Fatalf("read %s ready: %v", step, err)
	}
	var ready struct {
		LeaseChoices string `json:"leaseChoices"`
	}
	if err := json.Unmarshal(body, &ready); err != nil {
		t.Fatalf("decode %s ready: %v", step, err)
	}
	return ready.LeaseChoices
}

func TestLeaseChoiceFirstDeniedThenLaterOptionSucceeds(t *testing.T) {
	choices := []map[string]any{choiceSetDocument("zone",
		choiceOptionDocument("alpha", "resource-a", "resource-a2"),
		choiceOptionDocument("beta", "resource-b", "resource-b2"),
		choiceOptionDocument("gamma", "resource-g", "resource-g2"))}
	spans := []map[string]any{{"fromNode": "selected", "throughNode": "implemented", "choice": "zone"}}
	fixture := newChoiceFixture(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}, spans, choices)
	freezeWorkflowStateDir(t, fixture)
	client := &scriptedLease{acquire: func(req kudu.AcquireRequest) (kudu.Grant, error) {
		for _, resource := range req.Resources {
			if resource == "resource-a" || resource == "resource-a2" {
				return kudu.Grant{}, deniedBy("resource-a")
			}
		}
		return grantLease(), nil
	}}
	options := fixture.options(fixture.planning)
	options.LeaseClient = client
	outcome, err := Run(context.Background(), options)
	if err != nil || outcome.Stopped != "" {
		t.Fatalf("Run = %+v, %v", outcome, err)
	}
	// Attempt 1 tries alpha's complete key set; on denial attempt 2 tries beta's.
	acquires := client.recorded()
	if len(acquires) < 2 {
		t.Fatalf("acquisitions = %v, want alpha denied then beta granted", acquires)
	}
	if got := acquires[0]; len(got) != 2 || got[0] != "resource-a" || got[1] != "resource-a2" {
		t.Fatalf("first candidate = %v, want alpha keys", got)
	}
	if got := acquires[1]; len(got) != 2 || got[0] != "resource-b" || got[1] != "resource-b2" {
		t.Fatalf("second candidate = %v, want beta keys", got)
	}
	// The selected option is exposed to the open steps and absent once closed.
	for _, step := range []string{"selected-1", "implemented-1"} {
		raw := readyLeaseChoices(t, outcome.RunDir, step)
		var env map[string]struct {
			Option string   `json:"option"`
			Leases []string `json:"leases"`
		}
		if err := json.Unmarshal([]byte(raw), &env); err != nil {
			t.Fatalf("%s KUDU_LEASE_CHOICES = %q: %v", step, raw, err)
		}
		zone, ok := env["zone"]
		if !ok || zone.Option != "beta" || len(zone.Leases) != 2 || zone.Leases[0] != "resource-b" {
			t.Fatalf("%s choices = %+v, want zone=beta", step, env)
		}
	}
	if raw := readyLeaseChoices(t, outcome.RunDir, "closed-1"); raw != "" {
		t.Fatalf("closed step received lease choices %q after the span closed", raw)
	}
	// Binding is in the journal, lease record and run-state file before the step.
	journal, err := OpenJournal(filepath.Join(outcome.RunDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	foundLease := false
	for _, entry := range journal.Entries() {
		if entry.Outcome == "lease" && len(entry.LeaseChoices) == 1 {
			binding := entry.LeaseChoices[0]
			if binding.Choice == "zone" && binding.Option == "beta" && len(binding.Leases) == 2 {
				foundLease = true
			}
		}
	}
	_ = journal.Close()
	if !foundLease {
		t.Fatal("the journal lease row did not carry the selected zone=beta binding")
	}
	planning, err := loadPlanning(outcome.RunDir)
	if err != nil {
		t.Fatal(err)
	}
	record, err := readLeaseRecord(planning)
	if err != nil || record == nil || len(record.Choices) != 1 || record.Choices[0].Option != "beta" {
		t.Fatalf("final lease record = %+v, %v", record, err)
	}
	state, err := readLeaseChoicesState(planning)
	if err != nil || state == nil || len(state.Bindings) != 1 || state.Bindings[0].Option != "beta" {
		t.Fatalf("lease choices state = %+v, %v", state, err)
	}
}

func TestLeaseChoiceN3DistinctAcrossThreeSpans(t *testing.T) {
	choices := []map[string]any{choiceSetDocument("zone",
		choiceOptionDocument("alpha", "resource-a"),
		choiceOptionDocument("beta", "resource-b"),
		choiceOptionDocument("gamma", "resource-g"))}
	spans := []map[string]any{
		{"atNode": "selected", "choice": "zone"},
		{"atNode": "implemented", "choice": "zone"},
		{"atNode": "closed", "choice": "zone"},
	}
	fixture := newChoiceFixture(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}, spans, choices)
	client := &scriptedLease{}
	options := fixture.options(fixture.planning)
	options.LeaseClient = client
	outcome, err := Run(context.Background(), options)
	if err != nil || outcome.Stopped != "" {
		t.Fatalf("Run = %+v, %v", outcome, err)
	}
	acquires := client.recorded()
	want := [][]string{{"resource-a"}, {"resource-b"}, {"resource-g"}}
	if len(acquires) != len(want) {
		t.Fatalf("acquisitions = %v, want %v", acquires, want)
	}
	for i := range want {
		if strings.Join(acquires[i], ",") != strings.Join(want[i], ",") {
			t.Fatalf("acquisition %d = %v, want %v", i, acquires[i], want[i])
		}
	}
}

func TestLeaseChoicePendingRetriesAllCandidatesAndReportsEveryBlocker(t *testing.T) {
	choices := []map[string]any{choiceSetDocument("zone",
		choiceOptionDocument("alpha", "resource-a"),
		choiceOptionDocument("beta", "resource-b"))}
	spans := []map[string]any{{"fromNode": "selected", "throughNode": "implemented", "choice": "zone"}}
	fixture := newChoiceFixture(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}, spans, choices)
	runDir := filepath.Dir(fixture.planning)
	planning, err := loadPlanning(runDir)
	if err != nil {
		t.Fatal(err)
	}
	planning.StateDir = t.TempDir()
	rewritePlanning(t, runDir, planning)
	pendingSeen := false
	client := &scriptedLease{}
	client.acquire = func(req kudu.AcquireRequest) (kudu.Grant, error) {
		client.mu.Lock()
		attempt := len(client.acquires)
		client.mu.Unlock()
		record, readErr := readLeaseRecord(planning)
		if readErr == nil && record != nil && record.Pending != nil && record.Pending.Attempt == 1 {
			if len(record.Pending.Candidates) != 2 ||
				len(record.Pending.Candidates[0].Blockers) != 1 || record.Pending.Candidates[0].Blockers[0].Resource != "resource-a" ||
				len(record.Pending.Candidates[1].Blockers) != 1 || record.Pending.Candidates[1].Blockers[0].Resource != "resource-b" {
				t.Fatalf("pending candidates = %+v, want blockers for both", record.Pending.Candidates)
			}
			if len(record.Pending.Tickets) != 2 || record.Pending.Tickets[0].TicketID == "" || record.Pending.Tickets[1].TicketID == "" {
				t.Fatalf("pending tickets = %+v, want one ticket per candidate", record.Pending.Tickets)
			}
			pendingSeen = true
		}
		if attempt <= 2 {
			return kudu.Grant{}, deniedBy(req.Resources[0])
		}
		if len(req.Resources) > 0 && req.Resources[0] == "resource-a" {
			return kudu.Grant{}, deniedBy("resource-a")
		}
		return grantLease(), nil
	}
	options := fixture.options(fixture.planning)
	options.LeaseClient = client
	options.LeaseRetryInterval = time.Millisecond
	options.LeasePendingTimeout = time.Second
	outcome, err := Run(context.Background(), options)
	if err != nil || outcome.Stopped != "" {
		t.Fatalf("Run = %+v, %v", outcome, err)
	}
	if !pendingSeen {
		t.Fatal("the pending record with both candidates and blockers was not observed")
	}
	acquires := client.recorded()
	if len(acquires) != 4 {
		t.Fatalf("acquisitions = %v, want four (alpha,beta denied then alpha denied, beta granted)", acquires)
	}
	if len(client.cancels) != 1 {
		t.Fatalf("cancels = %+v, want the losing candidate ticket canceled", client.cancels)
	}
}

func TestLeaseChoicePendingOverdueNamesAllCandidateBlockersAndKeepsTickets(t *testing.T) {
	choices := []map[string]any{choiceSetDocument("zone",
		choiceOptionDocument("alpha", "resource-a"),
		choiceOptionDocument("beta", "resource-b"))}
	spans := []map[string]any{{"fromNode": "selected", "throughNode": "implemented", "choice": "zone"}}
	fixture := newChoiceFixture(t, []string{evidenceReply("selected-1", "work.selected", "artifact-selected.json")}, spans, choices)
	freezeWorkflowStateDir(t, fixture)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls int
	overdueErr := ""
	client := &scriptedLease{acquire: func(req kudu.AcquireRequest) (kudu.Grant, error) {
		calls++
		if calls == 5 {
			planning, loadErr := loadPlanning(filepath.Dir(fixture.planning))
			record, err := readLeaseRecord(planning)
			if loadErr != nil {
				overdueErr = fmt.Sprintf("load planning: %v", loadErr)
			} else if err != nil || record == nil || record.Pending == nil {
				overdueErr = fmt.Sprintf("pending record = %+v, %v", record, err)
			} else if !record.Pending.Overdue {
				overdueErr = "pending overdue = false, want true after the timeout"
			} else if len(record.Pending.Tickets) != 2 || record.Pending.TicketID == "" {
				overdueErr = fmt.Sprintf("pending tickets = %+v, want both candidate tickets preserved", record.Pending.Tickets)
			} else if len(record.Pending.Candidates) != 2 ||
				len(record.Pending.Candidates[0].Blockers) == 0 || len(record.Pending.Candidates[1].Blockers) == 0 {
				overdueErr = fmt.Sprintf("pending candidates = %+v, want blockers for both", record.Pending.Candidates)
			} else if workflow, workflowErr := readWorkflowRecord(planning); workflowErr != nil || workflow == nil ||
				workflow.Suspension == nil || workflow.Suspension.Lease == nil || !workflow.Suspension.Lease.Overdue {
				overdueErr = fmt.Sprintf("workflow = %+v, %v, want overdue lease suspension", workflow, workflowErr)
			}
			cancel()
		}
		if len(req.Resources) > 0 && req.Resources[0] == "resource-a" {
			return kudu.Grant{}, deniedBy("resource-a")
		}
		return kudu.Grant{}, deniedBy("resource-b")
	}}
	options := fixture.options(fixture.planning)
	options.LeaseClient = client
	options.LeaseRetryInterval = 10 * time.Millisecond
	options.LeasePendingTimeout = time.Millisecond
	_, err := Run(ctx, options)
	if err == nil {
		t.Fatal("Run() error = nil, want cancellation after overdue observation")
	}
	if overdueErr != "" {
		t.Fatal(overdueErr)
	}
	for _, want := range []string{"canceled", "resource-a", "resource-b", "hartebeest"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q must contain %q", err.Error(), want)
		}
	}
	if strings.Contains(err.Error(), "deadline expired") {
		t.Fatalf("error %q must not stop on deadline expiry", err.Error())
	}
}

func TestLeaseChoiceBindingSurvivesResumeWithoutReroll(t *testing.T) {
	choices := []map[string]any{choiceSetDocument("zone",
		choiceOptionDocument("alpha", "resource-a"),
		choiceOptionDocument("beta", "resource-b"))}
	spans := []map[string]any{{"fromNode": "selected", "throughNode": "implemented", "choice": "zone"}}
	fixture := newChoiceFixture(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		`{"version":1,"step":"implemented-1","evidence":[]}`,
	}, spans, choices)
	firstClient := &scriptedLease{acquire: func(req kudu.AcquireRequest) (kudu.Grant, error) {
		if len(req.Resources) > 0 && req.Resources[0] == "resource-a" {
			return kudu.Grant{}, deniedBy("resource-a")
		}
		return grantLease(), nil
	}}
	first := fixture.options(fixture.planning)
	first.LeaseClient = firstClient
	firstOutcome, firstErr := Run(context.Background(), first)
	if firstOutcome.Stopped == "" {
		t.Fatalf("first run did not stop: outcome=%+v err=%v", firstOutcome, firstErr)
	}
	// The first run selected beta because alpha was denied.
	if got := firstClient.recorded(); len(got) < 2 || got[1][0] != "resource-b" {
		t.Fatalf("first run acquisitions = %v, want alpha denied then beta selected", got)
	}

	// Resume with a different reply server and a client that would grant alpha
	// immediately. If replay re-rolled, the first resumed request would name
	// alpha; the persisted binding requires beta only.
	fixture.server.Close()
	fixture.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"id": "msg_resume", "type": "assistant",
				"text":   evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
				"finish": "stop", "time": map[string]any{"completed": 1.0},
			}},
			"cursor": map[string]any{"next": nil},
		})
	}))
	t.Cleanup(fixture.server.Close)
	// The resumed implemented step must also see a completion reply.
	resumeReplies := []string{
		evidenceReply("implemented-2", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}
	fixture.server.Close()
	var calls int
	fixture.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		index := calls
		calls++
		if index >= len(resumeReplies) {
			index = len(resumeReplies) - 1
		}
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"id": "msg_resume", "type": "assistant", "text": resumeReplies[index],
				"finish": "stop", "time": map[string]any{"completed": 1.0},
			}},
			"cursor": map[string]any{"next": nil},
		})
	}))
	t.Cleanup(fixture.server.Close)
	resumeClient := &scriptedLease{}
	resume := fixture.options(fixture.planning)
	resume.LeaseClient = resumeClient
	resumed, err := Run(context.Background(), resume)
	if err != nil || resumed.Stopped != "" {
		t.Fatalf("resume = %+v, %v", resumed, err)
	}
	for _, resources := range resumeClient.recorded() {
		for _, resource := range resources {
			if strings.HasPrefix(resource, "resource-a") {
				t.Fatalf("resume re-rolled to alpha: acquisitions = %v", resumeClient.recorded())
			}
		}
	}
	if raw := readyLeaseChoices(t, resumed.RunDir, "implemented-1"); !strings.Contains(raw, `"option":"beta"`) {
		t.Fatalf("resumed step choices = %q, want persisted beta", raw)
	}
}

// Two sequential chain spans from one two-option set: when the first span
// binds the second option (the first was denied), the second span must see only
// the other option, never the already-bound one.
func TestSpanScheduleDualChainAlternateGetsTheOtherOption(t *testing.T) {
	set := route.LeaseChoiceSet{Name: "zone", Options: []route.LeaseChoiceOption{
		{Name: "alpha", Leases: []string{"resource-a"}},
		{Name: "beta", Leases: []string{"resource-b"}},
	}}
	r := &route.Route{
		Edges: []string{
			"target-build->target-deploy", "target-deploy->target-validate",
			"target-validate->alternate-build", "alternate-build->alternate-deploy",
			"alternate-deploy->alternate-validate",
		},
		NodeLeases: []route.NodeLease{
			{FromNode: "target-build", ThroughNode: "target-validate", Choice: "zone"},
			{FromNode: "alternate-build", ThroughNode: "alternate-validate", Choice: "zone"},
		},
		LeaseChoices: []route.LeaseChoiceSet{set},
	}
	s := newSpanSchedule(r)
	s.advance("target-build")
	if candidates := s.candidateLeases(r); len(candidates) != 2 {
		t.Fatalf("target candidates = %v, want alpha and beta", candidates)
	}
	s.applyBindings(map[int]string{0: "beta"})
	s.advance("target-deploy")
	s.advance("target-validate")
	// At alternate-build the target span is closed and the alternate span opens.
	s.advance("alternate-build")
	alternate := s.candidateLeases(r)
	if len(alternate) != 1 {
		t.Fatalf("alternate candidates = %v, want only the other option", alternate)
	}
	if len(alternate[0].keys) != 1 || alternate[0].keys[0] != "resource-a" {
		t.Fatalf("alternate keys = %v, want resource-a", alternate[0].keys)
	}
}

func TestLeaseChoiceReuseSharesOneBinding(t *testing.T) {
	choices := []map[string]any{choiceSetDocument("zone",
		choiceOptionDocument("alpha", "resource-a"),
		choiceOptionDocument("beta", "resource-b"))}
	spans := []map[string]any{
		{"id": "primary", "atNode": "selected", "choice": "zone"},
		{"atNode": "implemented", "choice": "zone", "reuse": "primary"},
	}
	fixture := newChoiceFixture(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}, spans, choices)
	client := &scriptedLease{acquire: func(req kudu.AcquireRequest) (kudu.Grant, error) {
		if len(req.Resources) > 0 && req.Resources[0] == "resource-a" {
			return kudu.Grant{}, deniedBy("resource-a")
		}
		return grantLease(), nil
	}}
	options := fixture.options(fixture.planning)
	options.LeaseClient = client
	outcome, err := Run(context.Background(), options)
	if err != nil || outcome.Stopped != "" {
		t.Fatalf("Run = %+v, %v", outcome, err)
	}
	for _, step := range []string{"selected-1", "implemented-1"} {
		raw := readyLeaseChoices(t, outcome.RunDir, step)
		if !strings.Contains(raw, `"option":"beta"`) {
			t.Fatalf("%s choices = %q, want both spans on reused beta", step, raw)
		}
	}
	acquires := client.recorded()
	if len(acquires) < 2 {
		t.Fatalf("acquisitions = %v", acquires)
	}
	for i, resources := range acquires {
		if i == 0 {
			continue // first candidate alpha denied
		}
		if len(resources) != 1 || resources[0] != "resource-b" {
			t.Fatalf("acquisition %d = %v, want only the reused beta key", i, resources)
		}
	}
}

func TestSpanScheduleChoicesAreNwayAndDistinct(t *testing.T) {
	names := []string{"alpha", "beta", "gamma", "delta"}
	for n := 1; n <= 4; n++ {
		t.Run("N="+string(rune('0'+n)), func(t *testing.T) {
			set := route.LeaseChoiceSet{Name: "zone"}
			for i := 0; i < n; i++ {
				set.Options = append(set.Options, route.LeaseChoiceOption{
					Name: names[i], Leases: []string{"resource-" + names[i]},
				})
			}
			r := &route.Route{
				Edges:        []string{"s0->s1", "s1->s0", "s1->done"},
				NodeLeases:   []route.NodeLease{{AtNode: "s0", Choice: "zone"}},
				LeaseChoices: []route.LeaseChoiceSet{set},
			}
			s := newSpanSchedule(r)
			s.advance("s0")
			candidates := s.candidateLeases(r)
			if len(candidates) != n {
				t.Fatalf("N=%d candidates = %d, want %d", n, len(candidates), n)
			}
		})
	}
	// N=3 with three distinct spans: each span takes a different option, and a
	// loop re-entry keeps the chosen option rather than re-rolling.
	set := route.LeaseChoiceSet{Name: "zone", Options: []route.LeaseChoiceOption{
		{Name: "alpha", Leases: []string{"resource-a"}},
		{Name: "beta", Leases: []string{"resource-b"}},
		{Name: "gamma", Leases: []string{"resource-g"}},
	}}
	r := &route.Route{
		Edges: []string{"s0->s1", "s1->s2", "s2->s3", "s3->s0"},
		NodeLeases: []route.NodeLease{
			{AtNode: "s0", Choice: "zone"},
			{AtNode: "s1", Choice: "zone"},
			{AtNode: "s2", Choice: "zone"},
		},
		LeaseChoices: []route.LeaseChoiceSet{set},
	}
	s := newSpanSchedule(r)
	s.advance("s0")
	first := s.candidateLeases(r)
	if len(first) != 3 {
		t.Fatalf("first span candidates = %v", first)
	}
	s.advance("s1")
	second := s.candidateLeases(r)
	if len(second) != 3 {
		t.Fatalf("second span should see three first, got %v", second)
	}
	s.applyBindings(map[int]string{0: "alpha"})
	second = s.candidateLeases(r)
	if len(second) != 2 {
		t.Fatalf("second span candidates after first bound alpha = %d, want 2", len(second))
	}
	for _, candidate := range second {
		for _, key := range candidate.keys {
			if key == "resource-a" {
				t.Fatalf("second span chose the bound alpha key: %v", candidate)
			}
		}
	}
	s.advance("s2")
	s.applyBindings(map[int]string{1: "beta"})
	third := s.candidateLeases(r)
	if len(third) != 1 || len(third[0].keys) != 1 || third[0].keys[0] != "resource-g" {
		t.Fatalf("third span candidates = %v, want gamma only", third)
	}
	// Loop re-entry to s0 keeps alpha even though beta/gamma are still free.
	s.advance("s3")
	s.advance("s0")
	reentered := s.candidateLeases(r)
	if len(reentered) != 1 || reentered[0].keys[0] != "resource-a" {
		t.Fatalf("re-entry candidates = %v, want persisted alpha only", reentered)
	}
	_ = lease.DefaultTTL
}
