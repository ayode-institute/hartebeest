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

	"github.com/ayode-institute/hartebeest/internal/catalog"
	"github.com/ayode-institute/hartebeest/internal/config"
)

func archiveRunFixture(t *testing.T) (runDir, stateDir string) {
	t.Helper()
	runDir = t.TempDir()
	stateDir = filepath.Join(t.TempDir(), "state")
	planning := `{"version":1,"runId":"run-1","configPath":"/c","machinePath":"/m","cwd":"/w",` +
		`"sassabyRoot":"/r","stateDir":"` + stateDir + `"}`
	if err := os.WriteFile(filepath.Join(runDir, "planning.json"), []byte(planning), 0o600); err != nil {
		t.Fatal(err)
	}
	return runDir, stateDir
}

func writeArchive(t *testing.T, runDir, step, name, body string, at time.Time) string {
	t.Helper()
	dir := filepath.Join(runDir, "steps", step)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
	return path
}

// The local archivist log is append-only and deduplicated by the artifact's
// digest: a suspended run publishes its archive once, and a later terminal
// archive is added after it.
func TestPublishArchiveAppendsOnceAndKeepsTheNewestRecord(t *testing.T) {
	runDir, stateDir := archiveRunFixture(t)
	writeArchive(t, runDir, "fixing-1", "work.abandoned.md",
		"# Archive record\nF2 remains blocked on operator evidence.\n", time.Now().Add(-time.Hour))
	if err := PublishArchive(runDir); err != nil {
		t.Fatal(err)
	}
	if err := PublishArchive(runDir); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(stateDir, "archivist.log")
	first, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if count := strings.Count(string(first), "====="); count != 2 {
		t.Fatalf("headers = %d, want one archive header (header wraps two lines)", count)
	}
	if !strings.Contains(string(first), "step=fixing-1") || !strings.Contains(string(first), "F2 remains blocked") {
		t.Fatalf("log = %q", first)
	}

	writeArchive(t, runDir, "fixing-2", "work.suspended.md",
		"# Suspended archive\nNo completed turn arrived.\n", time.Now().Add(time.Hour))
	if err := PublishArchive(runDir); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(second), "step=fixing-2") || !strings.Contains(string(second), "No completed turn arrived") {
		t.Fatalf("second archive missing: %q", second)
	}
	if strings.Count(string(second), "step=fixing-1") != 1 {
		t.Fatalf("the first archive was duplicated: %q", second)
	}
}

func archiveConfiguration(t *testing.T) *config.Config {
	t.Helper()
	root := t.TempDir()
	configPath := copyExamples(t, root)
	roles := filepath.Join(root, "roles")
	if err := copyTree(t, filepath.Join(roles, "router"), filepath.Join(roles, "agent-archivist")); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(roles, "agent-archivist", "manifest.json")
	var manifest map[string]any
	if err := json.Unmarshal(mustRead(t, manifestPath), &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["role"] = "agent-archivist"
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
	authored["agents"].(map[string]any)["agent-archivist"] = map[string]any{
		"selection": "preferred",
		"choices":   []any{map[string]any{"provider": "example", "model": "default"}},
	}
	authored["instructions"].(map[string]any)["agent-archivist"] = map[string]any{"packet": "roles/agent-archivist"}
	encoded, err = json.MarshalIndent(authored, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	configuration, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("archivist configuration: %v", err)
	}
	return configuration
}

// The archivist launch is written and accepted before the stop is parked: the
// prompt names the stopped step and the archive is published as a local log.
func TestArchiveStopLaunchesTheArchivistAndPublishesItsRecord(t *testing.T) {
	configuration := archiveConfiguration(t)
	answer := `{"version":1,"step":"fixing-1-archive","evidence":[{"name":"work.suspended","artifact":"work.suspended.md"}]}`
	runDir := t.TempDir()
	archiveDir := filepath.Join(runDir, "steps", "fixing-1-archive")
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		// The fake archivist writes the artifact while its turn is read.
		if err := os.MkdirAll(archiveDir, 0o700); err == nil {
			_ = os.WriteFile(filepath.Join(archiveDir, "work.suspended.md"),
				[]byte("# Suspended archive\nThe stop left F2 open.\n"), 0o600)
		}
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"data":   []any{map[string]any{"id": "msg_1", "type": "assistant", "text": answer, "finish": "stop"}},
			"cursor": map[string]any{"next": nil},
		})
	}))
	t.Cleanup(server.Close)

	stateDir := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(filepath.Join(runDir, "planning.json"), []byte(
		`{"version":1,"runId":"run-archive","configPath":"`+configuration.Path()+`","machinePath":"`+
			filepath.Join("../../examples/machine.json")+`","cwd":"`+t.TempDir()+`","sassabyRoot":"`+t.TempDir()+
			`","stateDir":"`+stateDir+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	projection, err := configuration.Projection()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "agents.projection.json"), projection, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(runDir, "steps", "fixing-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	outcome := &Outcome{
		RunDir: runDir, RoutePath: filepath.Join(runDir, "route.accepted.json"),
		JournalPath: filepath.Join(runDir, "journal.jsonl"), Stopped: "fixing-1",
		Steps: []StepResult{{StepID: "fixing-1", State: "fixing", Agent: "agent-fixer"}},
	}
	if err := ArchiveStop(context.Background(), Options{
		Klipspringer: fakeBinary(t),
		Env:          []string{"FAKE_URL=" + server.URL, "FAKE_RUN_DIR=" + t.TempDir()},
		ReadyTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second,
	}, outcome); err != nil {
		t.Fatalf("archive: %v", err)
	}
	prompt, err := os.ReadFile(filepath.Join(archiveDir, "prompt.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"stopped step: fixing-1", "state: fixing", "agent: agent-fixer", "side archive step"} {
		if !strings.Contains(string(prompt), want) {
			t.Fatalf("prompt lacks %q: %s", want, prompt)
		}
	}
	if _, err := os.Stat(filepath.Join(archiveDir, "launch.json")); err != nil {
		t.Fatalf("archive launch record: %v", err)
	}
	if err := PublishArchive(runDir); err != nil {
		t.Fatal(err)
	}
	logBody, err := os.ReadFile(filepath.Join(stateDir, "archivist.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logBody), "step=fixing-1-archive") || !strings.Contains(string(logBody), "F2 open") {
		t.Fatalf("archivist log = %q", logBody)
	}
}
