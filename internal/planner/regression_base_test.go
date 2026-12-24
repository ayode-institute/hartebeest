// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package planner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestPreparationFailureAbortsBeforeThePlannerLaunches intentionally uses only
// the planning API that existed before top-level preparation. It is also copied
// unchanged onto the base commit for the behavioural red-at-base proof.
func TestPreparationFailureAbortsBeforeThePlannerLaunches(t *testing.T) {
	root := t.TempDir()
	copyPlannerExamples(t, "../../examples", root)
	configPath := filepath.Join(root, "agents.json")
	machinePath := filepath.Join(root, "machine.json")
	for _, args := range [][]string{
		{"init"},
		{"add", "."},
		{"-c", "user.email=fixture@example.invalid", "-c", "user.name=Fixture", "commit", "-m", "fixture"},
	} {
		command := exec.Command("git", args...)
		command.Dir = root
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "init.sh"), []byte("exit 7\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	reply := string(routeDocument(t, machinePath, "Resolve the fixture"))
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
	defer server.Close()

	stateRoot := t.TempDir()
	launchMarker := filepath.Join(t.TempDir(), "launch-marker")
	outcome, err := Plan(context.Background(), Options{
		ConfigPath:   configPath,
		MachinePath:  machinePath,
		Cwd:          root,
		StateRoot:    stateRoot,
		SassabyRoot:  t.TempDir(),
		RegistryRoot: filepath.Join(t.TempDir(), "registry"),
		RegistryLeaf: filepath.Join(t.TempDir(), "leaf"),
		IssueRef:     "owner/project#120",
		Prompt:       "Resolve the fixture",
		Klipspringer: fakeBinary(t),
		Env: []string{
			"FAKE_URL=" + server.URL,
			"FAKE_RUN_DIR=" + t.TempDir(),
			"FAKE_LAUNCH_MARKER=" + launchMarker,
		},
		ReadyTimeout: 5 * time.Second,
		IdleTimeout:  5 * time.Second,
	})
	if !errors.Is(err, ErrPlanner) {
		t.Fatalf("Plan returned outcome %+v and error %v; want ErrPlanner for the preparation failure", outcome, err)
	}
	if outcome != nil {
		t.Fatalf("preparation failure returned an outcome: %+v", outcome)
	}
	failures, globErr := filepath.Glob(filepath.Join(stateRoot, "runs", "*", "failure.json"))
	if globErr != nil || len(failures) != 1 {
		t.Fatalf("locate the single failure record: paths=%v err=%v", failures, globErr)
	}
	raw, readErr := os.ReadFile(failures[0])
	if readErr != nil {
		t.Fatal(readErr)
	}
	var failure struct {
		Kind string `json:"kind"`
		Rule string `json:"rule"`
	}
	if err := json.Unmarshal(raw, &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Kind != "preparation" || failure.Rule != "P9" {
		t.Fatalf("failure record = %+v; want kind preparation and rule P9", failure)
	}
	if _, err := os.Stat(launchMarker); !os.IsNotExist(err) {
		t.Fatalf("the planner launch marker exists after preparation failed: %v", err)
	}
	readyFiles, globErr := filepath.Glob(filepath.Join(stateRoot, "runs", "*", "ready.json"))
	if globErr != nil {
		t.Fatal(globErr)
	}
	if len(readyFiles) != 0 {
		t.Fatalf("the fake planner wrote its ready file after preparation failed: %v", readyFiles)
	}
}
