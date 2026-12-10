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
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A run refuses to resume against an input that moved, which is right. An operator
// raising a machine's bounds is the other case: the run has to be able to record the
// change, or it can only be abandoned for having been judged.
func TestRepinRecordsADeliberateChangeToTheMachine(t *testing.T) {
	runDir := t.TempDir()
	machinePath := filepath.Join(t.TempDir(), "machine.json")
	if err := os.WriteFile(machinePath, []byte(`{"version":1,"maxVisits":6}`), 0o600); err != nil {
		t.Fatal(err)
	}
	planning := `{"version":1,"runId":"run-fixture","configPath":"/c","machinePath":"` + machinePath +
		`","cwd":"/w","stateRoot":"/s","sassabyRoot":"/r","plannerAgent":"agent-planning"}`
	if err := os.WriteFile(filepath.Join(runDir, "planning.json"), []byte(planning), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(`{"version":1,"maxVisits":6}`))
	recorded := hex.EncodeToString(sum[:])
	inputs := `{"inputs":[{"name":"machine.json","path":"` + machinePath + `","sha256":"` + recorded + `","bytes":29}]}`
	if err := os.WriteFile(filepath.Join(runDir, "inputs.json"), []byte(inputs), 0o600); err != nil {
		t.Fatal(err)
	}
	route := `{"version":1,"machine":{"id":"m","version":1,"sha256":"` + recorded + `"},"entry":"a","steps":{}}`
	if err := os.WriteFile(filepath.Join(runDir, "route.accepted.json"), []byte(route), 0o600); err != nil {
		t.Fatal(err)
	}

	// Nothing moved yet: a repin changes nothing and says so.
	if changed, err := Repin(context.Background(), RepinOptions{RunDir: runDir, Reason: "nothing"}); err != nil || len(changed) != 0 {
		t.Fatalf("an unchanged run reported %v %v", changed, err)
	}

	// The operator raises the bound.
	if err := os.WriteFile(machinePath, []byte(`{"version":1,"maxVisits":8}`), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := Repin(context.Background(), RepinOptions{RunDir: runDir, Reason: "the operator raised the bound"})
	if err != nil {
		t.Fatalf("repin: %v", err)
	}
	if len(changed) == 0 {
		t.Fatal("a moved machine was reported as unchanged")
	}

	freshBody, _ := os.ReadFile(machinePath)
	freshSum := sha256.Sum256(freshBody)
	fresh := hex.EncodeToString(freshSum[:])
	var manifest struct {
		Inputs []struct {
			Name   string `json:"name"`
			SHA256 string `json:"sha256"`
		} `json:"inputs"`
	}
	raw, _ := os.ReadFile(filepath.Join(runDir, "inputs.json"))
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Inputs[0].SHA256 != fresh {
		t.Fatalf("the manifest still records %s, want %s", manifest.Inputs[0].SHA256, fresh)
	}
	routeBody, _ := os.ReadFile(filepath.Join(runDir, "route.accepted.json"))
	if !strings.Contains(string(routeBody), fresh) {
		t.Fatal("the route still names the old machine")
	}

	// The reason is on the record, and a repin without one is refused.
	journal, err := OpenJournalRead(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range journal.Entries() {
		if entry.Outcome == "repinned" && strings.Contains(entry.Reason, "raised the bound") {
			found = true
		}
	}
	if !found {
		t.Fatal("no journal entry records the change")
	}
	if _, err := Repin(context.Background(), RepinOptions{RunDir: runDir}); err == nil {
		t.Fatal("a repin without a reason was accepted")
	}
}

// The configuration is a frozen input like the machine, and it lives outside the
// run directory too: the verifier hashes the document the plan names, so the run's
// copy keeps matching its old digest while the live file has moved. A repin that
// reads the copy reports "nothing changed" about a run that cannot start.
func TestRepinRecordsADeliberateChangeToTheConfiguration(t *testing.T) {
	fixture := newFixture(t, []string{evidenceReply("selected-1", "work.selected", "artifact-selected.json")})
	runDir := filepath.Dir(fixture.planning)
	// A storage-v2 run files its copies under inputs/; that is the layout a
	// launcher reads, so it is the one the refresh has to cover.
	manifestPath := filepath.Join(runDir, "inputs.json")
	var record map[string]any
	if err := json.Unmarshal(mustRead(t, manifestPath), &record); err != nil {
		t.Fatal(err)
	}
	for _, entry := range record["inputs"].([]any) {
		input := entry.(map[string]any)
		name, _ := input["name"].(string)
		if name == "agents.authored.json" || name == "agents.projection.json" {
			input["path"] = "inputs/" + name
		}
	}
	encoded, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, append(encoded, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(fixture.config)
	if err != nil {
		t.Fatal(err)
	}
	// Nothing has moved yet.
	if changed, err := Repin(context.Background(), RepinOptions{RunDir: runDir, Reason: "nothing"}); err != nil || len(changed) != 0 {
		t.Fatalf("an unchanged run reported %v %v", changed, err)
	}

	// The operator adds a provider model: a real change that keeps the document
	// valid, and one that moves the projection as well as the document.
	var document map[string]any
	if err := json.Unmarshal(body, &document); err != nil {
		t.Fatal(err)
	}
	providers := document["providers"].(map[string]any)
	example := providers["example"].(map[string]any)
	example["models"].(map[string]any)["alternate"] = map[string]any{"id": "alternate-model", "context_window_tokens": 131072}
	updated, err := json.MarshalIndent(document, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fixture.config, updated, 0o600); err != nil {
		t.Fatal(err)
	}

	changed, err := Repin(context.Background(), RepinOptions{RunDir: runDir, Reason: "the operator added a provider model"})
	if err != nil {
		t.Fatalf("repin: %v", err)
	}
	for _, name := range []string{"agents.authored.json", "agents.projection.json"} {
		if !reportsInput(changed, name) {
			t.Fatalf("a moved %s was not reported: %v", name, changed)
		}
	}

	// The run's copy is rewritten to the bytes the repin digested. A launcher
	// reads the copy, so a record whose digest describes the live document while
	// its copy still holds the old one describes two different runs.
	copied, err := os.ReadFile(filepath.Join(runDir, "inputs", "agents.authored.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(copied) != string(updated) {
		t.Fatalf("the run's copy was not refreshed:\n%s", copied)
	}
	projectedCopy, err := os.ReadFile(filepath.Join(runDir, "inputs", "agents.projection.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(projectedCopy), "alternate-model") {
		t.Fatalf("the run's projection copy was not refreshed:\n%s", projectedCopy)
	}
	sum := sha256.Sum256(updated)
	if recorded := recordedDigest(t, runDir, "agents.authored.json"); recorded != hex.EncodeToString(sum[:]) {
		t.Fatalf("the manifest records %s, want the live document %s", recorded, hex.EncodeToString(sum[:]))
	}
	// And the freeze check the repin exists to satisfy now passes.
	if _, err := Status(runDir); err != nil {
		t.Fatalf("the run still refuses to load: %v", err)
	}
}

// reportsInput reports whether a repin's detail names one changed input: each
// entry reads "<name> <old> -> <new>".
func reportsInput(detail []string, name string) bool {
	for _, line := range detail {
		if strings.HasPrefix(line, name+" ") {
			return true
		}
	}
	return false
}

func recordedDigest(t *testing.T, runDir, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(runDir, "inputs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Inputs []struct {
			Name   string `json:"name"`
			SHA256 string `json:"sha256"`
		} `json:"inputs"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, input := range manifest.Inputs {
		if input.Name == name {
			return input.SHA256
		}
	}
	t.Fatalf("%s is not a recorded input", name)
	return ""
}
