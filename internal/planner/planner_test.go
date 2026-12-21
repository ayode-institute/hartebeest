// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package planner

import (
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
	options := fixture(t, string(routeDocument(t, "../../examples/machine.json", "Resolve issue #8121 from repo")))
	options.Context = "request-marker: issue body and fleet state"
	outcome, err := Plan(context.Background(), options)
	if err != nil || outcome.Route == nil {
		t.Fatalf("context-bearing plan: %+v %v", outcome, err)
	}
	prompt, err := os.ReadFile(filepath.Join(outcome.RunDir, "planning.prompt"))
	if err != nil || !strings.Contains(string(prompt), "request-marker") {
		t.Fatalf("request data missing from the composed prompt: %v", err)
	}
	if strings.Contains(outcome.Route.Prompt, "request-marker") {
		t.Fatal("request data leaked into the quoted operator prompt")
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
	document := routeDocument(t, "../../examples/machine.json", "a different prompt")
	options := fixture(t, string(document))
	outcome, err := Plan(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Refusal == nil || outcome.Refusal.Kind != "route-refused" || outcome.Refusal.Rule != "R8" {
		t.Fatalf("outcome: %+v", outcome.Refusal)
	}
	raw, err := os.ReadFile(outcome.RefusalPath)
	if err != nil {
		t.Fatal(err)
	}
	var recorded Refusal
	if err := json.Unmarshal(raw, &recorded); err != nil || recorded.Rule != "R8" || recorded.Message == "" {
		t.Fatalf("refusal record: %+v %v", recorded, err)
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

// R8 requires the route to quote the operator prompt byte for byte, so the
// composed prompt must say exactly where it starts and ends. Three live planning
// runs refused rather than guess a boundary.
func TestComposePromptLabelsTheOperatorPrompt(t *testing.T) {
	document := &machine.Machine{ID: "fixture", Version: 1}
	prompt := string(composePrompt("Resolve issue #1", request.Data{Facts: "request-marker"}, []byte("{}"), []byte("{}"), document,
		map[string]config.MCPServer{"api-check": {Path: "tools/api-check", Build: []string{"go", "build", "."}}},
		map[string][]string{"agent-implementation": {"api-check"}}))
	if !strings.HasPrefix(prompt, "## Operator prompt (exactly 16 bytes, sha256 ") {
		t.Fatalf("the operator prompt is not labelled at the head: %q", prompt[:90])
	}
	if !strings.Contains(prompt, "\n\nResolve issue #1\n\n<!-- end of operator prompt") {
		t.Fatalf("the operator prompt has no bounded body: %q", prompt[:160])
	}
	if !strings.Contains(prompt, "## Request facts\n\nrequest-marker") {
		t.Fatal("request data is not labelled")
	}
	if !strings.Contains(prompt, "ending at the end-of-operator-prompt marker") {
		t.Fatal("R8 does not state the boundary")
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
		ConfigPath:   "../../examples/agents.json",
		MachinePath:  "../../examples/machine.json",
		Cwd:          t.TempDir(),
		StateRoot:    t.TempDir(),
		SassabyRoot:  t.TempDir(),
		RegistryRoot: filepath.Join(t.TempDir(), "registry"),
		RegistryLeaf: filepath.Join(t.TempDir(), "leaf"),
		IssueRef:     "owner/project#1",
		Prompt:       "Resolve issue #8121 from repo",
		Klipspringer: fakeBinary(t),
		Env:          []string{"FAKE_URL=" + server.URL, "FAKE_RUN_DIR=" + t.TempDir()},
		ReadyTimeout: 5 * time.Second,
		IdleTimeout:  5 * time.Second,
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
