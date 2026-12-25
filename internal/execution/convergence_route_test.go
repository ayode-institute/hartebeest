// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/planner"
)

const convergenceMachine = `{
  "version": 2,
  "id": "convergence-fixture",
  "start": "reviewed",
  "terminalStates": ["closed"],
  "holdingStates": ["disposition"],
  "maxVisits": 6,
  "onExhausted": "disposition",
  "states": {
    "reviewed": {
      "agents": ["router"],
      "next": [
        {"to": "fixing", "when": [{"evidence": "feature-review.verdict", "field": "verdict", "equals": "request_changes"}]},
        {"to": "disposition", "when": [{"evidence": "feature-review.verdict", "field": "verdict", "equals": "blocked"}]}
      ],
      "exit": ["feature-review.verdict"],
      "convergence": {"evidence": "feature-review.verdict", "findings": "findings", "id": "id", "after": 2, "route": "disposition"}
    },
    "fixing": {"agents": ["implementer"], "next": ["reviewed"], "exit": ["findings.addressed"]},
    "disposition": {"agents": ["router"], "next": ["closed"], "exit": ["findings.disposed"]},
    "closed": {"agents": ["router"], "next": [], "exit": ["route.closed"], "evidence": {"route.closed": {"outcome": "string", "delivered": "boolean"}}}
  }
}`

func convergenceRouteDocument(t *testing.T, path string) []byte {
	t.Helper()
	document, err := machine.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	route := map[string]any{
		"version": 2, "prompt": "Resolve the fixture",
		"machine": map[string]any{"id": document.ID, "version": document.Version, "sha256": document.Digest},
		"entry":   document.Start,
		"steps": map[string]any{
			"reviewed":    map[string]any{"agent": "router", "objective": "Review the work"},
			"fixing":      map[string]any{"agent": "implementer", "objective": "Fix the findings"},
			"disposition": map[string]any{"agent": "router", "objective": "Disposition the repeated finding"},
			"closed":      map[string]any{"agent": "router", "objective": "Record the completion"},
		},
		"edges":     []string{"reviewed->fixing", "reviewed->disposition", "fixing->reviewed", "disposition->closed"},
		"terminal":  []string{"closed"},
		"rationale": "A repeated finding leaves the fixing loop for disposition.",
	}
	encoded, err := json.MarshalIndent(route, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func planRouteFrom(t *testing.T, fixture *runFixture, route []byte) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"id": "msg_1", "type": "assistant", "text": string(route), "finish": "stop",
				"time": map[string]any{"completed": 1.0},
			}},
			"cursor": map[string]any{"next": nil},
		})
	}))
	defer server.Close()
	fixture.registryRoot = filepath.Join(t.TempDir(), "registry")
	outcome, err := planner.Plan(context.Background(), planner.Options{
		ConfigPath: fixture.config, MachinePath: fixture.machine, Cwd: fixture.target,
		StateRoot: t.TempDir(), SassabyRoot: fixture.sassaby, StorageRoot: fixture.storageRoot,
		RegistryRoot: fixture.registryRoot, RegistryLeaf: filepath.Join(t.TempDir(), "leaf"),
		IssueRef: "owner/project#1", Prompt: "Resolve the fixture",
		Context:      `{"background":"background-marker","facts":"facts-marker"}`,
		Klipspringer: fixture.fake, Env: []string{"FAKE_URL=" + server.URL, "FAKE_RUN_DIR=" + t.TempDir()},
		ReadyTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second, SkipPreflight: true,
	})
	if err != nil || outcome.Refusal != nil {
		t.Fatalf("plan: %+v %v", outcome, err)
	}
	return outcome.RoutePath
}

// The route runner, not only the comparison helper, must leave the fixing loop:
// the second review repeats F2 and the journal routes to disposition instead of
// starting fixing-2.
func TestRunRoutesARepeatedReviewToDisposition(t *testing.T) {
	root := t.TempDir()
	fixture := &runFixture{
		config: copyExamples(t, root), machine: filepath.Join(root, "machine.json"),
		target: t.TempDir(), sassaby: t.TempDir(), fake: fakeBinary(t),
	}
	if err := os.WriteFile(fixture.machine, []byte(convergenceMachine), 0o600); err != nil {
		t.Fatal(err)
	}
	replies := []string{
		evidenceReply("reviewed-1", "feature-review.verdict", "verdict-1.json"),
		evidenceReply("fixing-1", "findings.addressed", "fix-1.json"),
		evidenceReply("reviewed-2", "feature-review.verdict", "verdict-2.json"),
		evidenceReply("disposition-1", "findings.disposed", "disposed.json"),
		evidenceReply("closed-1", "route.closed", "archive.json"),
	}
	var calls int
	fixture.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		index := calls
		if index >= len(replies) {
			index = len(replies) - 1
		}
		calls++
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"id": "msg_1", "type": "assistant", "text": replies[index], "finish": "stop",
				"time": map[string]any{"completed": 1.0},
			}},
			"cursor": map[string]any{"next": nil},
		})
	}))
	t.Cleanup(fixture.server.Close)
	for name, body := range map[string]string{
		"verdict-1.json": `{"verdict":"request_changes","findings":[{"id":"F2"},{"id":"F4"}]}`,
		"verdict-2.json": `{"verdict":"request_changes","findings":[{"id":"F2"},{"id":"F5"}]}`,
		"fix-1.json":     `{"status":"done"}`,
		"disposed.json":  `{"outcome":"decided"}`,
		"archive.json":   `{"outcome":"delivered","delivered":true}`,
	} {
		if err := os.WriteFile(filepath.Join(fixture.target, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(fixture.target, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	routePath := planRouteFrom(t, fixture, convergenceRouteDocument(t, fixture.machine))
	outcome, err := Run(context.Background(), fixture.options(routePath))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome.Terminal != "closed" || outcome.Stopped != "" {
		t.Fatalf("outcome terminal=%q stopped=%q", outcome.Terminal, outcome.Stopped)
	}
	journal, err := OpenJournalRead(filepath.Join(filepath.Dir(routePath), "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range journal.Entries() {
		if entry.Outcome == "routed" && entry.State == "reviewed" && entry.ToState == "disposition" {
			found = true
			if !strings.Contains(entry.Reason, "convergence: finding(s) F2 repeated") {
				t.Fatalf("routing reason = %q", entry.Reason)
			}
		}
		if entry.Outcome == "completed" && entry.StepID == "fixing-2" {
			t.Fatal("the second fixing visit was launched")
		}
		// The repeated id is on both review rows, so the convergence check is
		// answerable from the journal instead of a question the route cannot
		// produce (#8341).
		if entry.Outcome == "completed" && entry.State == "reviewed" && !containsID(decisionFindingIDs(entry.Decision), "F2") {
			t.Fatalf("%s decision = %q, want F2", entry.StepID, entry.Decision)
		}
	}
	if !found {
		t.Fatal("the second review did not route to disposition")
	}
}

const sameEdgeConvergenceMachine = `{
  "version": 2,
  "id": "same-edge-convergence-fixture",
  "start": "reviewed",
  "terminalStates": ["closed"],
  "holdingStates": ["disposition"],
  "maxVisits": 8,
  "onExhausted": "disposition",
  "states": {
    "reviewed": {
      "agents": ["router"],
      "next": [
        {"to": "disposition", "when": [{"evidence": "feature-review.verdict", "field": "verdict", "equals": "blocked"}]}
      ],
      "exit": ["feature-review.verdict"],
      "convergence": {"evidence": "feature-review.verdict", "findings": "findings", "id": "id", "after": 2, "route": "disposition"}
    },
    "disposition": {
      "agents": ["router"],
      "next": [
        {"to": "reviewed", "when": [{"evidence": "findings.disposed", "field": "outcome", "equals": "revise"}]},
        {"to": "closed", "when": [{"evidence": "findings.disposed", "field": "outcome", "equals": "close"}]}
      ],
      "exit": ["findings.disposed"]
    },
    "closed": {"agents": ["router"], "next": [], "exit": ["route.closed"], "evidence": {"route.closed": {"outcome": "string", "delivered": "boolean"}}}
  }
}`

func sameEdgeConvergenceRouteDocument(t *testing.T, path string) []byte {
	t.Helper()
	document, err := machine.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	route := map[string]any{
		"version": 2, "prompt": "Resolve the fixture",
		"machine": map[string]any{"id": document.ID, "version": document.Version, "sha256": document.Digest},
		"entry":   document.Start,
		"steps": map[string]any{
			"reviewed":    map[string]any{"agent": "router", "objective": "Review the work"},
			"disposition": map[string]any{"agent": "router", "objective": "Disposition the repeated finding"},
			"closed":      map[string]any{"agent": "router", "objective": "Record the completion"},
		},
		"edges":     []string{"reviewed->disposition", "disposition->reviewed", "disposition->closed"},
		"terminal":  []string{"closed"},
		"rationale": "A repeated finding enters disposal even when the verdict edge also reached it.",
	}
	encoded, err := json.MarshalIndent(route, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

// A convergence whose route is the same state the verdict edge selected must
// still be journaled and surfaced to the state it enters. The journal is the
// permanent record and the next prompt is how the holding state knows that the
// review repeated unresolved findings.
func TestConvergenceMatchingTheVerdictEdgeIsRecordedAndSurfaced(t *testing.T) {
	root := t.TempDir()
	fixture := &runFixture{
		config: copyExamples(t, root), machine: filepath.Join(root, "machine.json"),
		target: t.TempDir(), sassaby: t.TempDir(), fake: fakeBinary(t),
	}
	if err := os.WriteFile(fixture.machine, []byte(sameEdgeConvergenceMachine), 0o600); err != nil {
		t.Fatal(err)
	}
	replies := []string{
		evidenceReply("reviewed-1", "feature-review.verdict", "verdict-1.json"),
		evidenceReply("disposition-1", "findings.disposed", "disposed-1.json"),
		evidenceReply("reviewed-2", "feature-review.verdict", "verdict-2.json"),
		evidenceReply("disposition-2", "findings.disposed", "disposed-2.json"),
		evidenceReply("closed-1", "route.closed", "archive.json"),
	}
	var calls int
	fixture.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		index := calls
		if index >= len(replies) {
			index = len(replies) - 1
		}
		calls++
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"id": "msg_1", "type": "assistant", "text": replies[index], "finish": "stop",
				"time": map[string]any{"completed": 1.0},
			}},
			"cursor": map[string]any{"next": nil},
		})
	}))
	t.Cleanup(fixture.server.Close)
	for name, body := range map[string]string{
		"verdict-1.json":  `{"verdict":"blocked","findings":[{"id":"F2"},{"id":"F4"}]}`,
		"verdict-2.json":  `{"verdict":"blocked","findings":[{"id":"F2"},{"id":"F5"}]}`,
		"disposed-1.json": `{"outcome":"revise"}`,
		"disposed-2.json": `{"outcome":"close"}`,
		"archive.json":    `{"outcome":"delivered","delivered":true}`,
	} {
		if err := os.WriteFile(filepath.Join(fixture.target, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(fixture.target, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	routePath := planRouteFrom(t, fixture, sameEdgeConvergenceRouteDocument(t, fixture.machine))
	outcome, err := Run(context.Background(), fixture.options(routePath))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome.Terminal != "closed" || outcome.Stopped != "" {
		t.Fatalf("outcome terminal=%q stopped=%q", outcome.Terminal, outcome.Stopped)
	}
	journal, err := OpenJournalRead(filepath.Join(filepath.Dir(routePath), "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	records := 0
	for _, entry := range journal.Entries() {
		if entry.Outcome != "routed" || entry.State != "reviewed" || entry.ToState != "disposition" {
			continue
		}
		if entry.Convergence == nil {
			continue
		}
		records++
		if entry.Convergence.Evidence != "feature-review.verdict" || entry.Convergence.After != 2 || entry.Convergence.Route != "disposition" {
			t.Fatalf("convergence record = %+v", entry.Convergence)
		}
		if len(entry.Convergence.Findings) != 1 || entry.Convergence.Findings[0] != "F2" {
			t.Fatalf("convergence findings = %v, want [F2]", entry.Convergence.Findings)
		}
		if !strings.Contains(entry.Reason, "convergence: finding(s) F2 repeated in 2 reviews; routed to disposition") {
			t.Fatalf("routing reason = %q", entry.Reason)
		}
	}
	if records != 1 {
		t.Fatalf("convergence records = %d, want 1", records)
	}
	runDir := filepath.Dir(routePath)
	freshPrompt, err := os.ReadFile(filepath.Join(runDir, "steps", "disposition-1", "prompt.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(freshPrompt), "Convergence notice") {
		t.Fatalf("the first disposition prompt carried a convergence notice:\n%s", freshPrompt)
	}
	convergedPrompt, err := os.ReadFile(filepath.Join(runDir, "steps", "disposition-2", "prompt.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Convergence notice", "`F2`", "2 consecutive reviews", "feature-review.verdict", "disposition"} {
		if !strings.Contains(string(convergedPrompt), want) {
			t.Fatalf("the convergence-entered prompt does not contain %q:\n%s", want, convergedPrompt)
		}
	}
	if _, err := os.Stat(filepath.Join(runDir, "steps", "disposition-3")); !os.IsNotExist(err) {
		t.Fatalf("an extra disposition visit was launched (err=%v)", err)
	}
}
