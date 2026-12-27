// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package planner

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/announcement"
	"github.com/ayode-institute/hartebeest/internal/config"
	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/request"
	"github.com/ayode-institute/hartebeest/internal/route"
)

func TestPlanAcceptsAValidRoute(t *testing.T) {
	document := routeDocument(t, "../../examples/machine.json", "Resolve issue #8121 from repo")
	options := fixture(t, string(document))
	outcome, err := Plan(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Refusal != nil || outcome.Route == nil || len(outcome.Route.Steps) != 4 {
		t.Fatalf("outcome: %+v", outcome)
	}
	accepted, err := os.ReadFile(outcome.RoutePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(accepted)) != strings.TrimSpace(string(document)) {
		t.Fatalf("accepted route is not the planner's object:\n%s", accepted)
	}
	for _, name := range []string{"agents.authored.json", "agents.projection.json", "catalog.json", "machine.json", "prompt.txt", "planner.packet.json", "planning.prompt", "launch.json", "reply.raw", "reply.json", "route.accepted.json", "planning.json", "inputs.json"} {
		if _, err := os.Stat(filepath.Join(outcome.RunDir, name)); err != nil {
			t.Fatalf("missing run artifact %s: %v", name, err)
		}
	}
	var projection map[string]json.RawMessage
	raw, err := os.ReadFile(filepath.Join(outcome.RunDir, "agents.projection.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &projection); err != nil {
		t.Fatal(err)
	}
	if len(projection) != 2 || projection["providers"] == nil || projection["agents"] == nil {
		t.Fatalf("projection carries %v", projection)
	}
	var planning struct {
		RunID       string `json:"runId"`
		SessionID   string `json:"sessionId"`
		RouteSHA256 string `json:"routeSha256"`
		ReplySHA256 string `json:"replySha256"`
	}
	raw, err = os.ReadFile(filepath.Join(outcome.RunDir, "planning.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &planning); err != nil {
		t.Fatal(err)
	}
	if planning.RunID == "" || planning.SessionID != "ses_fixture" || len(planning.RouteSHA256) != 64 || len(planning.ReplySHA256) != 64 {
		t.Fatalf("planning record: %+v", planning)
	}
}

func TestPlanFillsTheOperatorPromptFromTheHarness(t *testing.T) {
	const canonical = "Resolve issue #8121 from repo"
	unit := "path /repo/#8121/`tick`/<tag>&\"quoted\"\tline\r\nsnowman ☃\n"
	multiKilobyte := strings.Repeat(unit, 160)
	if len(multiKilobyte) <= 8<<10 {
		t.Fatalf("multi-kilobyte fixture is only %d bytes", len(multiKilobyte))
	}
	tests := []struct {
		name        string
		prompt      string
		replyPrompt string
		omitPrompt  bool
	}{
		{name: "omitted", prompt: canonical, omitPrompt: true},
		{name: "drifted", prompt: canonical, replyPrompt: "Resolve issue #8218 from repo"},
		{name: "multi-kilobyte", prompt: multiKilobyte, replyPrompt: strings.Repeat(unit, 32)},
		{name: "exact", prompt: canonical, replyPrompt: canonical},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			document := routeDocument(t, "../../examples/machine.json", test.replyPrompt)
			if test.omitPrompt {
				document = withoutPrompt(t, document)
			}
			reply := string(document)
			options := fixture(t, reply)
			options.Prompt = test.prompt
			outcome, err := Plan(context.Background(), options)
			if err != nil {
				t.Fatal(err)
			}
			if outcome.Refusal != nil || outcome.Route == nil {
				t.Fatalf("outcome: route=%+v refusal=%+v", outcome.Route, outcome.Refusal)
			}
			if outcome.Route.Prompt != options.Prompt || len(outcome.Route.Prompt) != len(options.Prompt) {
				t.Fatalf("route prompt has %d bytes, want the exact %d source bytes", len(outcome.Route.Prompt), len(options.Prompt))
			}

			accepted, err := os.ReadFile(outcome.RoutePath)
			if err != nil {
				t.Fatal(err)
			}
			var acceptedMembers map[string]json.RawMessage
			if err := json.Unmarshal(accepted, &acceptedMembers); err != nil {
				t.Fatal(err)
			}
			encodedPrompt, ok := acceptedMembers["prompt"]
			if !ok {
				t.Fatal("accepted route omits prompt")
			}
			var acceptedPrompt string
			if err := json.Unmarshal(encodedPrompt, &acceptedPrompt); err != nil {
				t.Fatal(err)
			}
			if acceptedPrompt != options.Prompt || len(acceptedPrompt) != len(options.Prompt) {
				t.Fatalf("accepted prompt has %d bytes, want the exact %d source bytes", len(acceptedPrompt), len(options.Prompt))
			}

			rawReply, err := os.ReadFile(filepath.Join(outcome.RunDir, "reply.raw"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(rawReply, []byte(reply)) {
				t.Fatal("reply.raw differs from the planner's reply")
			}
			replyJSON, err := os.ReadFile(filepath.Join(outcome.RunDir, "reply.json"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(replyJSON, document) {
				t.Fatal("reply.json differs from the extracted planner object")
			}
			var replyMembers map[string]json.RawMessage
			if err := json.Unmarshal(replyJSON, &replyMembers); err != nil {
				t.Fatal(err)
			}
			if test.omitPrompt {
				if _, present := replyMembers["prompt"]; present {
					t.Fatal("the omitted-prompt fixture unexpectedly carries prompt")
				}
			}
			expectedMembers := len(replyMembers)
			if _, present := replyMembers["prompt"]; !present {
				expectedMembers++
			}
			if len(acceptedMembers) != expectedMembers {
				t.Fatalf("accepted member count = %d, want %d including the injected prompt", len(acceptedMembers), expectedMembers)
			}
			for member, replyValue := range replyMembers {
				acceptedValue, present := acceptedMembers[member]
				if !present {
					t.Fatalf("accepted route dropped member %q", member)
				}
				if member != "prompt" && !bytes.Equal(acceptedValue, replyValue) {
					t.Fatalf("accepted route rewrote member %q", member)
				}
			}

			machineDocument, err := machine.Load("../../examples/machine.json")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := route.Load(outcome.RoutePath, machineDocument, route.Options{Prompt: options.Prompt}); err != nil {
				t.Fatalf("execution re-load refused the accepted route: %v", err)
			}
		})
	}
}

func TestPlanFreezesPerIssueAnnouncement(t *testing.T) {
	document := routeDocument(t, "../../examples/machine.json", "Resolve issue #8121 from repo")
	options := fixture(t, string(document))
	options.Announcement = &announcement.Announcement{
		Provider: "gitlab", Locator: "group/project!14",
		Program:       "/repo/.agents/board/enqueue-transition.sh",
		ProgramSHA256: "abc", TimeoutSeconds: 45,
	}
	outcome, err := Plan(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Route == nil || outcome.Route.Announcement == nil {
		t.Fatalf("route accepted no announcement: %+v", outcome)
	}
	if outcome.Route.Announcement.Provider != "gitlab" || outcome.Route.Announcement.Locator != "group/project!14" {
		t.Fatalf("route announcement = %+v", outcome.Route.Announcement)
	}
	if outcome.Route.Prompt != options.Prompt {
		t.Fatalf("accepted prompt = %q, want %q", outcome.Route.Prompt, options.Prompt)
	}
	var planning struct {
		Announcement *announcement.Announcement `json:"announcement"`
	}
	raw, err := os.ReadFile(filepath.Join(outcome.RunDir, "planning.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &planning); err != nil {
		t.Fatal(err)
	}
	if planning.Announcement == nil || planning.Announcement.Provider != "gitlab" || planning.Announcement.TimeoutSeconds != 45 {
		t.Fatalf("planning announcement = %+v", planning.Announcement)
	}
}

func TestPlanRecordsAMalformedReply(t *testing.T) {
	options := fixture(t, "I am unable to plan this route.")
	outcome, err := Plan(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Refusal == nil || outcome.Refusal.Kind != "malformed-reply" || outcome.Route != nil {
		t.Fatalf("outcome: %+v", outcome)
	}
	if outcome.Refusal.ReplySHA256 == "" || outcome.Refusal.ReplyBytes == 0 {
		t.Fatalf("refusal does not bind the raw reply: %+v", outcome.Refusal)
	}
	raw, err := os.ReadFile(filepath.Join(outcome.RunDir, "reply.raw"))
	if err != nil || string(raw) != "I am unable to plan this route." {
		t.Fatalf("raw reply: %q %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(outcome.RunDir, "route.accepted.json")); !os.IsNotExist(err) {
		t.Fatal("a refused route was also accepted")
	}
}

func TestPlanKeepsRequestDataOutOfTheQuotedPrompt(t *testing.T) {
	options := fixture(t, string(routeDocument(t, "../../examples/machine.json", "Resolve issue #9999 from repo")))
	options.Context = "request-marker: issue body and fleet state"
	outcome, err := Plan(context.Background(), options)
	if err != nil || outcome.Route == nil {
		t.Fatalf("context-bearing plan: %+v %v", outcome, err)
	}
	prompt, err := os.ReadFile(filepath.Join(outcome.RunDir, "planning.prompt"))
	if err != nil || !strings.Contains(string(prompt), "request-marker") {
		t.Fatalf("request data missing from the composed prompt: %v", err)
	}
	if outcome.Route.Prompt != options.Prompt {
		t.Fatalf("route prompt = %q, want %q", outcome.Route.Prompt, options.Prompt)
	}
	if strings.Contains(outcome.Route.Prompt, "request-marker") {
		t.Fatal("request data leaked into the quoted operator prompt")
	}
	accepted, err := os.ReadFile(outcome.RoutePath)
	if err != nil {
		t.Fatal(err)
	}
	var acceptedRoute struct {
		Prompt string `json:"prompt"`
	}
	if err := json.Unmarshal(accepted, &acceptedRoute); err != nil {
		t.Fatal(err)
	}
	if acceptedRoute.Prompt != options.Prompt {
		t.Fatalf("accepted prompt = %q, want %q", acceptedRoute.Prompt, options.Prompt)
	}
	record, err := os.ReadFile(filepath.Join(outcome.RunDir, "planning.json"))
	if err != nil || !strings.Contains(string(record), "request-marker") {
		t.Fatalf("planning receipt does not carry the request data: %v", err)
	}
}

func TestPlanRecordsAPlannerRefusal(t *testing.T) {
	options := fixture(t, `{"version":1,"refusal":"the prompt names no selectable issue"}`)
	outcome, err := Plan(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Refusal == nil || outcome.Refusal.Kind != "planner-refused" || !strings.Contains(outcome.Refusal.Message, "selectable issue") {
		t.Fatalf("outcome: %+v", outcome.Refusal)
	}
	if outcome.Route != nil {
		t.Fatal("a planner refusal produced a route")
	}
}

func TestPlanRecordsARefusalWithItsRule(t *testing.T) {
	document := routeDocument(t, "../../examples/machine.json", "Resolve issue #8121 from repo")
	var value map[string]any
	if err := json.Unmarshal(document, &value); err != nil {
		t.Fatal(err)
	}
	value["machine"].(map[string]any)["sha256"] = strings.Repeat("0", 64)
	altered, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	options := fixture(t, string(altered))
	outcome, err := Plan(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Refusal == nil || outcome.Refusal.Kind != "route-refused" || outcome.Refusal.Rule != "R2" {
		t.Fatalf("outcome: %+v", outcome.Refusal)
	}
	raw, err := os.ReadFile(outcome.RefusalPath)
	if err != nil {
		t.Fatal(err)
	}
	var recorded Refusal
	if err := json.Unmarshal(raw, &recorded); err != nil || recorded.Rule != "R2" || recorded.Message == "" {
		t.Fatalf("refusal record: %+v %v", recorded, err)
	}
	if recorded.ReplySHA256 == "" || recorded.ReplySHA256 != outcome.Refusal.ReplySHA256 {
		t.Fatalf("refusal does not bind the reply digest: %+v", recorded)
	}
}

func TestPlanRecordsTheOffendingStep(t *testing.T) {
	document := routeDocument(t, "../../examples/machine.json", "Resolve issue #8121 from repo")
	var value map[string]any
	if err := json.Unmarshal(document, &value); err != nil {
		t.Fatal(err)
	}
	steps := value["steps"].(map[string]any)
	steps["implemented"].(map[string]any)["agent"] = "router" // that state does not admit the router
	altered, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	options := fixture(t, string(altered))
	outcome, err := Plan(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Refusal == nil || outcome.Refusal.Rule != "R4" || outcome.Refusal.Step != "implemented" {
		t.Fatalf("outcome: %+v", outcome.Refusal)
	}
}

// The harness owns prompt fidelity, so the composed prompt labels the operator
// prompt and tells the planner that it may omit the route's prompt member.
func TestComposePromptSuppliesTheOperatorPrompt(t *testing.T) {
	document := &machine.Machine{ID: "fixture", Version: 1}
	prompt := string(composePrompt("Resolve issue #1", request.Data{Facts: "request-marker"}, []byte("{}"), []byte("{}"), document,
		map[string]config.MCPServer{"api-check": {Path: "tools/api-check", Build: []string{"go", "build", "."}}},
		map[string][]string{"agent-implementation": {"api-check"}}))
	if !strings.HasPrefix(prompt, "## Operator prompt (exactly 16 bytes, sha256 ") {
		t.Fatalf("the operator prompt is not labelled at the head: %q", prompt[:90])
	}
	if !strings.Contains(prompt, "\n\nResolve issue #1\n\n<!-- end of operator prompt; the harness writes the prompt member -->") {
		t.Fatalf("the operator prompt has no bounded body: %q", prompt[:160])
	}
	if !strings.Contains(prompt, "## Request facts\n\nrequest-marker") {
		t.Fatal("request data is not labelled")
	}
	for _, want := range []string{
		`the harness fills "prompt" with exactly the 16 bytes`,
		"You are not asked to reproduce it",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the prompt does not state %q", want)
		}
	}
	for _, unwanted := range []string{
		"byte for byte, without that heading",
		"copy the 16 bytes above verbatim",
	} {
		if strings.Contains(prompt, unwanted) {
			t.Fatalf("the prompt still asks for transcription: %q", unwanted)
		}
	}
}

// The planner cannot declare a server it was never told about: the prompt lists
// the servers and the subset each agent may declare, and states the rule.
func TestComposePromptNamesTheDeclarableMCPServers(t *testing.T) {
	document := &machine.Machine{ID: "fixture", Version: 1}
	prompt := string(composePrompt("Resolve issue #1", request.Data{}, []byte("{}"), []byte("{}"), document,
		map[string]config.MCPServer{
			"api-check":   {Path: "tools/api-check", Build: []string{"go", "build", "."}},
			"ops-console": {Path: "tools/ops-console", Build: []string{"go", "build", "."}},
		},
		map[string][]string{"agent-implementation": {"api-check", "ops-console"}}))
	for _, want := range []string{
		"## MCP servers a step may declare",
		"| agent-implementation | api-check, ops-console |",
		"The servers are api-check, ops-console.",
		"R10: a step's mcp list names only servers its agent may declare",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the prompt does not state %q", want)
		}
	}
	// A configuration with no servers says so rather than offering an empty table.
	empty := string(composePrompt("Resolve issue #1", request.Data{}, []byte("{}"), []byte("{}"), document, nil, nil))
	if !strings.Contains(empty, "declares no MCP servers") {
		t.Fatal("an empty server set is not stated")
	}
}

func TestExtractObject(t *testing.T) {
	valid := `{"version":1,"nested":{"a":"}"},"list":[1,2]}`
	accepted, err := ExtractObject([]byte(valid))
	if err != nil || string(accepted) != valid {
		t.Fatalf("plain object: %q %v", accepted, err)
	}
	// A preamble and a fenced block are habits of the writer, not second answers:
	// the object is still the one thing the reply says.
	for name, reply := range map[string]string{
		"fenced":                   "```json\n" + valid + "\n```\n",
		"prose-first":              "Here is the route: " + valid,
		"prose-after":              valid + " and that is all",
		"prose-both-sides":         "Summary follows.\n" + valid + "\nThat is the whole route.",
		"fenced-with-prose":        "The route follows.\n```json\n" + valid + "\n```\nNothing else moved.",
		"unmatched-brace-in-prose": "See {below} for the route: " + valid,
	} {
		if accepted, err := ExtractObject([]byte(reply)); err != nil || string(accepted) != valid {
			t.Fatalf("%s: %q %v", name, accepted, err)
		}
	}
	// Ambiguity is what still refuses: two objects, or none that parses.
	for name, reply := range map[string]string{
		"empty":               "",
		"no-object":           "no json here",
		"two-objects":         valid + valid,
		"unterminated":        `{"version":1`,
		"example-then-answer": `For example {"version":9} and the real answer is ` + valid,
		// An envelope that forgets one bracket still carries members that parse on
		// their own. Taking one would answer with something the step never said.
		"broken-envelope":            `{"version":1,"step":"plan-reviewed-3","handoff":{"to":"planned","yoursToDecide":["a","b"}}`,
		"broken-envelope-one-member": `{"version":1,"handoff":{"to":"planned"}`,
	} {
		if _, err := ExtractObject([]byte(reply)); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
}

func withoutPrompt(t *testing.T, document []byte) []byte {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal(document, &value); err != nil {
		t.Fatal(err)
	}
	delete(value, "prompt")
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func routeDocument(t *testing.T, machinePath, prompt string) []byte {
	t.Helper()
	document, err := machine.Load(machinePath)
	if err != nil {
		t.Fatal(err)
	}
	route := map[string]any{
		"version": 2,
		"prompt":  prompt,
		"machine": map[string]any{"id": document.ID, "version": document.Version, "sha256": document.Digest},
		"entry":   document.Start,
		"steps": map[string]any{
			"selected":    map[string]any{"agent": "router", "objective": "Confirm the work is selected"},
			"implemented": map[string]any{"agent": "implementer", "objective": "Deliver the change"},
			"disposition": map[string]any{"agent": "router", "objective": "Decide how to proceed"},
			"closed":      map[string]any{"agent": "router", "objective": "Record completion"},
		},
		"edges": []string{
			"selected->implemented", "selected->disposition",
			"implemented->closed", "implemented->selected",
			"disposition->selected", "disposition->implemented", "disposition->closed",
		},
		"terminal":  []string{"closed"},
		"rationale": "The selected outcome decides whether the change is implemented.",
	}
	encoded, err := json.MarshalIndent(route, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func TestPlanningRequiresALeaf(t *testing.T) {
	options := fixture(t, `{}`)
	options.RegistryLeaf = ""
	if _, err := Plan(context.Background(), options); err == nil {
		t.Fatal("a planning launch without a leaf was accepted")
	}
	options.RegistryLeaf = "relative/leaf"
	if _, err := Plan(context.Background(), options); err == nil {
		t.Fatal("a planning launch with a relative leaf was accepted")
	}
}

func fixture(t *testing.T, reply string) Options {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/session/ses_fixture/message" {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"id": "msg_1", "type": "assistant", "text": reply, "finish": "stop",
				"time": map[string]any{"completed": 1.0},
			}},
			"cursor": map[string]any{"next": nil},
		})
	}))
	t.Cleanup(server.Close)
	return Options{
		ConfigPath:    "../../examples/agents.json",
		MachinePath:   "../../examples/machine.json",
		Cwd:           t.TempDir(),
		StateRoot:     t.TempDir(),
		SassabyRoot:   t.TempDir(),
		RegistryRoot:  filepath.Join(t.TempDir(), "registry"),
		RegistryLeaf:  filepath.Join(t.TempDir(), "leaf"),
		IssueRef:      "owner/project#1",
		Prompt:        "Resolve issue #8121 from repo",
		Klipspringer:  fakeBinary(t),
		Env:           []string{"FAKE_URL=" + server.URL, "FAKE_RUN_DIR=" + t.TempDir()},
		ReadyTimeout:  5 * time.Second,
		IdleTimeout:   5 * time.Second,
		SkipPreflight: true,
	}
}

func fakeBinary(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-klipspringer")
	command := exec.Command("go", "build", "-o", path, "./testdata/fakeklipspringer")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build fake klipspringer: %v: %s", err, output)
	}
	return path
}

// The planning receipt is consumed by the transition validator from a different working
// directory. The relative inputs the CLI accepted must be recorded absolute.
func TestPlanRecordsInputPathsAbsolute(t *testing.T) {
	options := fixture(t, string(routeDocument(t, "../../examples/machine.json", "Resolve issue #8121 from repo")))
	if filepath.IsAbs(options.ConfigPath) || filepath.IsAbs(options.MachinePath) {
		t.Skip("the fixture is already absolute")
	}
	outcome, err := Plan(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	var record struct {
		ConfigPath  string `json:"configPath"`
		MachinePath string `json:"machinePath"`
	}
	raw, err := os.ReadFile(filepath.Join(outcome.RunDir, "planning.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(record.ConfigPath) || !strings.HasSuffix(record.ConfigPath, filepath.Join("examples", "agents.json")) {
		t.Fatalf("configPath = %q, want an absolute examples/agents.json", record.ConfigPath)
	}
	if !filepath.IsAbs(record.MachinePath) || !strings.HasSuffix(record.MachinePath, filepath.Join("examples", "machine.json")) {
		t.Fatalf("machinePath = %q, want an absolute examples/machine.json", record.MachinePath)
	}
}

// The prompt is the schema the model is held to: a member it cannot see is a
// member R1 forbids it to write. Leases are spans, so the skeleton carries
// `nodeLeases` and a step carries no `locks`; the graph rule is the subgraph the
// change traverses, not the whole reachable graph.
func TestPromptDeclaresSpansAndASubgraph(t *testing.T) {
	document := &machine.Machine{ID: "fixture", Version: 1}
	body := string(composePrompt("Resolve issue #1", request.Data{}, []byte("{}"), []byte("{}"), document, nil, nil))
	if !strings.Contains(body, `"nodeLeases"`) {
		t.Fatal("the route skeleton does not show nodeLeases, so a planner emitting spans would be refused by R1")
	}
	if strings.Contains(body, `"locks": ["<a lease key`) {
		t.Fatal("the route skeleton still offers per-step locks")
	}
	if !strings.Contains(body, "SUBGRAPH this change traverses") {
		t.Fatal("R3 still describes the whole reachable graph")
	}
	if !strings.Contains(body, "Edges you do not write are not carried") {
		t.Fatal("R5 still demands every machine edge among the declared states")
	}
}

// Lease choices are generic and N-way: the prompt names arbitrary opaque
// options (alpha/beta/gamma) and carries no backend-specific vocabulary.
func TestPromptDescribesGenericNwayLeaseChoices(t *testing.T) {
	document := &machine.Machine{ID: "fixture", Version: 1}
	body := string(composePrompt("Resolve issue #1", request.Data{}, []byte("{}"), []byte("{}"), document, nil, nil))
	for _, want := range []string{`"leaseChoices"`, "alpha", "beta", "gamma", "R14 (lease choices)"} {
		if !strings.Contains(body, want) {
			t.Fatalf("the route prompt does not describe lease choices (%q missing)", want)
		}
	}
	lower := strings.ToLower(body)
	for _, forbidden := range []string{"bl" + "ue", "gre" + "en", "colo" + "ur", "col" + "or", "part" + "ition", "comple" + "ment"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("the generic route prompt contains backend vocabulary %q", forbidden)
		}
	}
}

// A frozen api-check selection is a member the model may write, so the prompt
// must show it; R12 is the rule it is held to, and the refusal locator must
// understand a two-digit rule name.
func TestPromptShowsTheSelectionFreezeAndR12(t *testing.T) {
	document := &machine.Machine{ID: "fixture", Version: 1}
	body := string(composePrompt("Resolve issue #1", request.Data{}, []byte("{}"), []byte("{}"), document, nil, nil))
	if !strings.Contains(body, `"spec"`) || !strings.Contains(body, "api-check-selection") {
		t.Fatal("the route skeleton does not show the frozen api-check selection")
	}
	if !strings.Contains(body, "R12 (issue #8474)") {
		t.Fatal("the prompt does not state R12")
	}
	if rule, _ := refusalLocation(`machine refused: R12: state "api-checked" freezes selection kind "bvt"`); rule != "R12" {
		t.Fatalf("a two-digit rule was not located: %q", rule)
	}
}

// The planner is a live step too: Blesbok's paused verdict holds it past the
// reply window, and the reply that completes after the pause is accepted.
func TestPlanWaitsThroughAPausedDeclaration(t *testing.T) {
	document := routeDocument(t, "../../examples/machine.json", "Resolve issue #8121 from repo")
	const idle = 100 * time.Millisecond
	const pause = 1200 * time.Millisecond
	var started time.Time
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/session/ses_fixture/message" {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		if time.Since(started) < pause {
			_ = json.NewEncoder(writer).Encode(map[string]any{"data": []any{map[string]any{
				"id": "msg_working", "type": "assistant", "text": "working", "finish": "tool-calls",
			}}})
			return
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"data": []any{map[string]any{
			"id": "msg_answer", "type": "assistant", "text": string(document), "finish": "stop",
		}}})
	}))
	defer server.Close()
	instanceRunDir := filepath.Join(t.TempDir(), "planner-instance")
	options := fixture(t, string(document))
	options.Env = []string{"FAKE_URL=" + server.URL, "FAKE_RUN_DIR=" + instanceRunDir}
	options.IdleTimeout = idle
	leaf := options.RegistryLeaf
	if err := os.MkdirAll(leaf, 0o700); err != nil {
		t.Fatal(err)
	}
	started = time.Now()
	now := started.UTC().Format(time.RFC3339Nano)
	row := `{"v":1,"ts":"` + now + `","state":"paused","verdict":"paused","instance":"planner-instance","idleMs":0}` + "\n"
	if err := os.WriteFile(filepath.Join(leaf, "@liveness"), []byte(row), 0o600); err != nil {
		t.Fatal(err)
	}
	outcome, err := Plan(context.Background(), options)
	if err != nil {
		t.Fatalf("paused planning was cut by the idle window: %v", err)
	}
	if outcome.Route == nil || outcome.Refusal != nil {
		t.Fatalf("outcome = %+v", outcome)
	}
	if elapsed := time.Since(started); elapsed < pause {
		t.Fatalf("plan returned after %s, before the pause elapsed", elapsed)
	}
}
