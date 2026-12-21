// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/catalog"
	"github.com/ayode-institute/hartebeest/internal/config"
)

func arbiterConfiguration(t *testing.T) *config.Config {
	t.Helper()
	root := t.TempDir()
	configPath := copyExamples(t, root)
	return addArbiterConfiguration(t, root, configPath)
}

// addArbiterConfiguration adds the arbiter special agent and its packet to an
// existing fixture tree, then rebuilds the catalog and reloads the config.
func addArbiterConfiguration(t *testing.T, root, configPath string) *config.Config {
	t.Helper()
	roles := filepath.Join(root, "roles")
	if err := copyTree(t, filepath.Join(roles, "router"), filepath.Join(roles, "arbiter")); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(roles, "arbiter", "manifest.json")
	var manifest map[string]any
	if err := json.Unmarshal(mustRead(t, manifestPath), &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["role"] = "arbiter"
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, append(encoded, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	document, err := catalog.Build(roles)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err = document.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "catalog.json"), encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	var authored map[string]any
	if err := json.Unmarshal(mustRead(t, configPath), &authored); err != nil {
		t.Fatal(err)
	}
	authored["agents"].(map[string]any)["arbiter"] = map[string]any{
		"selection": "preferred",
		"choices":   []any{map[string]any{"provider": "example", "model": "default"}},
	}
	authored["special-agents"].(map[string]any)["arbiter"] = map[string]any{"agent": "arbiter"}
	authored["instructions"].(map[string]any)["arbiter"] = map[string]any{"packet": "roles/arbiter"}
	encoded, err = json.MarshalIndent(authored, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	configuration, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("arbiter configuration: %v", err)
	}
	return configuration
}

func arbiterAnswerServer(t *testing.T, answer string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data": []any{map[string]any{
				"id": "msg_1", "type": "assistant", "text": answer, "finish": "stop",
				"time": map[string]any{"completed": 1.0},
			}},
			"cursor": map[string]any{"next": nil},
		})
	}))
	t.Cleanup(server.Close)
	return server
}

func TestParseArbiterDecision(t *testing.T) {
	id := "q-1"
	for _, tc := range []struct {
		name string
		raw  string
		want string
		ref  string
	}{
		{"answer", `{"v":1,"questionId":"q-1","decision":"answer","answer":"A","artifacts":["x"]}`, "answer", ""},
		{"escalate", `{"v":1,"questionId":"q-1","decision":"escalate","reason":"needs the owner","owner":"human:operator"}`, "escalate", ""},
		{"stop", `{"v":1,"questionId":"q-1","decision":"stop","reason":"no"}`, "stop", ""},
		{"fenced", "```json\n{\"v\":1,\"questionId\":\"q-1\",\"decision\":\"answer\",\"answer\":\"A\",\"artifacts\":[\"x\"]}\n```", "answer", ""},
		{"wrong question", `{"v":1,"questionId":"q-2","decision":"answer","answer":"A","artifacts":["x"]}`, "", "question"},
		{"no evidence", `{"v":1,"questionId":"q-1","decision":"answer","answer":"A"}`, "", "evidence"},
		{"empty answer", `{"v":1,"questionId":"q-1","decision":"answer","answer":"","artifacts":["x"]}`, "", "empty"},
		{"no reason", `{"v":1,"questionId":"q-1","decision":"escalate"}`, "", "reason"},
		{"bad version", `{"v":2,"questionId":"q-1","decision":"stop","reason":"x"}`, "", "version"},
		{"unknown decision", `{"v":1,"questionId":"q-1","decision":"maybe"}`, "", "only decisions"},
		{"garbage", `not json`, "", "answered with"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decision, err := parseArbiterDecision([]byte(tc.raw), id)
			if tc.ref != "" {
				if err == nil || !strings.Contains(err.Error(), tc.ref) {
					t.Fatalf("parse = %+v, %v; want %q", decision, err, tc.ref)
				}
				return
			}
			if err != nil || decision.Decision != tc.want {
				t.Fatalf("parse = %+v, %v; want %s", decision, err, tc.want)
			}
		})
	}
}

func TestArbiterLaunchesOneShotAndRecordsTheDecision(t *testing.T) {
	configuration := arbiterConfiguration(t)
	server := arbiterAnswerServer(t, `{"v":1,"questionId":"q-1","decision":"answer","answer":"Use the narrow path.","artifacts":["docs/readme.md"]}`)
	runDir := t.TempDir()
	instanceDir := t.TempDir()
	planning := planningRecord{
		RunID: "run-fixture", Cwd: t.TempDir(), SassabyRoot: t.TempDir(),
		IssueDir: t.TempDir(), StateDir: t.TempDir(), EvidenceDir: t.TempDir(),
	}
	decision, err := runArbiter(context.Background(), configuration,
		Options{
			Klipspringer: fakeBinary(t),
			Env:          []string{"FAKE_URL=" + server.URL, "FAKE_RUN_DIR=" + t.TempDir()},
			ReadyTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second,
		},
		planning,
		arbiterQuestion{
			Step: "selected-1", State: "selected", Agent: "agent-implementer",
			CorrelationID: "q-1", InstanceDir: instanceDir, RunDir: runDir,
			Leaf: filepath.Join(t.TempDir(), "leaf"), IssueRef: "owner/project#1",
			Question: json.RawMessage(`{"questions":[{"question":"Which path?"}]}`),
		})
	if err != nil {
		t.Fatalf("runArbiter: %v", err)
	}
	if decision.Decision != "answer" || decision.Answer != "Use the narrow path." ||
		len(decision.Artifacts) != 1 || decision.Artifacts[0] != "docs/readme.md" {
		t.Fatalf("decision = %+v", decision)
	}
	directory := arbiterArtifactPath(instanceDir, "q-1")
	if _, err := os.Stat(filepath.Join(directory, "decision.json")); err != nil {
		t.Fatalf("decision record: %v", err)
	}
	envelope, err := os.ReadFile(filepath.Join(directory, "launch.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(envelope), `"agent-observer":true`) {
		t.Fatalf("launch envelope does not mark the arbiter as an observer:\n%s", envelope)
	}
	ready := mustRead(t, filepath.Join(directory, "ready.json"))
	var readyDocument map[string]any
	if err := json.Unmarshal(ready, &readyDocument); err != nil {
		t.Fatal(err)
	}
	readPaths, _ := readyDocument["readPaths"].(string)
	if readyDocument["arbiter"] != "1" || readyDocument["questionDisabled"] != "1" ||
		strings.TrimSpace(readPaths) == "" {
		t.Fatalf("arbiter environment = %+v", readyDocument)
	}
	var record map[string]any
	if err := json.Unmarshal(mustRead(t, filepath.Join(directory, "decision.json")), &record); err != nil {
		t.Fatal(err)
	}
	if record["questionId"] != "q-1" || record["role"] != "arbiter" || record["decision"] != "answer" {
		t.Fatalf("record = %+v", record)
	}
}

func TestQuestionBrokerRoutesOneQuestionToTheArbiter(t *testing.T) {
	configuration := arbiterConfiguration(t)
	server := arbiterAnswerServer(t, `{"v":1,"questionId":"q-1","decision":"answer","answer":"A","artifacts":["x"]}`)
	planning := planningRecord{
		RunID: "run-fixture", Cwd: t.TempDir(), SassabyRoot: t.TempDir(),
		IssueDir: t.TempDir(), StateDir: t.TempDir(), EvidenceDir: t.TempDir(),
	}
	runDir := t.TempDir()
	broker, err := newQuestionBroker(configuration,
		Options{
			Klipspringer: fakeBinary(t),
			Env:          []string{"FAKE_URL=" + server.URL, "FAKE_RUN_DIR=" + t.TempDir()},
			TmpRoot:      t.TempDir(),
			ReadyTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second,
		}, planning, runDir)
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()
	instanceDir := t.TempDir()
	broker.SetStep(questionStep{
		ID: "selected-1", State: "selected", Agent: "agent-implementer",
		InstanceDir: instanceDir, Leaf: filepath.Join(t.TempDir(), "leaf"), IssueRef: "owner/project#1",
	})
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", broker.SocketPath())
	}}}
	request, err := http.NewRequest(http.MethodPost, "http://unix/question", strings.NewReader(
		`{"step":"selected-1","correlationId":"q-1","question":{"questions":[{"question":"Which path?"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+broker.Token())
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
	var answer questionResponse
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Decision != "answer" || answer.Answer != "A" || len(answer.Artifacts) != 1 {
		t.Fatalf("answer = %+v", answer)
	}
}

func TestQuestionBrokerIsAbsentWithoutAnArbiter(t *testing.T) {
	configuration := transitionValidatorConfiguration(t)
	broker, err := newQuestionBroker(configuration, Options{}, planningRecord{}, t.TempDir())
	if err != nil {
		t.Fatalf("broker: %v", err)
	}
	if broker != nil {
		t.Fatal("a configuration without an arbiter started a callback listener")
	}
}

func TestQuestionBrokerRefusesAnUnattachedStep(t *testing.T) {
	configuration := arbiterConfiguration(t)
	broker, err := newQuestionBroker(configuration,
		Options{TmpRoot: t.TempDir()}, planningRecord{}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", broker.SocketPath())
	}}}
	request, err := http.NewRequest(http.MethodPost, "http://unix/question", strings.NewReader(
		`{"step":"other","correlationId":"q-1","question":{"questions":[{"question":"?"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+broker.Token())
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var answer questionResponse
	_ = json.NewDecoder(response.Body).Decode(&answer)
	if answer.Decision != "escalate" || !strings.Contains(answer.Reason, "not attached") {
		t.Fatalf("answer = %+v", answer)
	}
}

// Run gives a configured arbiter's step the callback socket, so the question
// tool has somewhere to ask. The fake Klipspringer records the environment it
// actually received; the socket itself is exercised by the broker test.
func TestRunPassesTheQuestionCallbackToTheStep(t *testing.T) {
	fixture := newFixtureWithPrepare(t, []string{
		evidenceReply("selected-1", "work.selected", "artifact-selected.json"),
		evidenceReply("implemented-1", "change.checkpointed", "artifact-implemented.json"),
		evidenceReply("closed-1", "route.closed", "artifact-closed.json"),
	}, "", "", func(t *testing.T, root, configPath string) {
		addArbiterConfiguration(t, root, configPath)
	})
	if _, err := Run(context.Background(), fixture.options(fixture.planning)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	runDir := filepath.Dir(fixture.planning)
	matches, err := filepath.Glob(filepath.Join(runDir, "steps", "*", "ready.json"))
	if err != nil || len(matches) == 0 {
		t.Fatalf("no step ready file: %v %v", matches, err)
	}
	var ready map[string]any
	if err := json.Unmarshal(mustRead(t, matches[0]), &ready); err != nil {
		t.Fatal(err)
	}
	socket, _ := ready["questionSocket"].(string)
	if strings.TrimSpace(socket) == "" {
		t.Fatalf("the step was not given a question callback socket: %+v", ready)
	}
}
