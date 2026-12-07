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
	"testing"
	"time"

	"github.com/ayode-institute/hartebeest/internal/catalog"
	"github.com/ayode-institute/hartebeest/internal/config"
	"github.com/ayode-institute/hartebeest/internal/machine"
)

// The seam had tests for its decision and its prompt and none for its launch, so it
// shipped writing a prompt and naming an envelope nobody had written. Klipspringer
// refused the launch — "invalid command arguments", in the step's own supervisor
// launch log — and because a judge that cannot answer must not block a step, every
// transition of the first state that named the hook passed unjudged.
func TestTheSupervisorLaunchesWithTheEnvelopeItNames(t *testing.T) {
	configuration := supervisorConfiguration(t)
	answer := `{"v":1,"decision":"pass","reason":"the verdict is complete and names its evidence"}`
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

	instanceDir := t.TempDir()
	decision, err := runSupervisor(context.Background(), configuration,
		Options{
			Klipspringer: fakeBinary(t),
			Env:          []string{"FAKE_URL=" + server.URL, "FAKE_RUN_DIR=" + t.TempDir()},
			ReadyTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second,
		},
		planningRecord{RunID: "run-fixture", Cwd: t.TempDir(), SassabyRoot: t.TempDir()},
		t.TempDir(), instanceDir, filepath.Join(t.TempDir(), "leaf"), "owner/project#7", "plan-reviewed-1", "plan-reviewed", "agent-plan-reviewer",
		machine.State{Exit: []string{"plan-review.verdict"}},
		[]byte(`{"version":1,"step":"plan-reviewed-1"}`), nil, nil)
	if err != nil {
		t.Fatalf("the supervisor could not be launched: %v", err)
	}
	if decision == nil || decision.Decision != supervisorPass {
		t.Fatalf("decision = %+v", decision)
	}
	if _, err := os.Stat(filepath.Join(instanceDir, "supervisor", "launch.json")); err != nil {
		t.Fatalf("the launch record the supervisor names does not exist: %v", err)
	}
}

// supervisorConfiguration is the example tree declaring a supervisor agent: the
// router's files under their own packet, a catalog rebuilt over both, and the three
// declarations an agent needs to be launchable.
func supervisorConfiguration(t *testing.T) *config.Config {
	t.Helper()
	root := t.TempDir()
	configPath := copyExamples(t, root)
	roles := filepath.Join(root, "roles")
	if err := copyTree(t, filepath.Join(roles, "router"), filepath.Join(roles, "supervisor")); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(roles, "supervisor", "manifest.json")
	var manifest map[string]any
	if err := json.Unmarshal(mustRead(t, manifestPath), &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["role"] = "supervisor"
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
	authored["agents"].(map[string]any)["supervisor"] = map[string]any{
		"selection": "preferred",
		"choices":   []any{map[string]any{"provider": "example", "model": "default"}},
	}
	authored["special-agents"].(map[string]any)["supervisor"] = map[string]any{"agent": "supervisor"}
	authored["instructions"].(map[string]any)["supervisor"] = map[string]any{"packet": "roles/supervisor"}
	encoded, err = json.MarshalIndent(authored, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	configuration, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("supervisor configuration: %v", err)
	}
	return configuration
}
