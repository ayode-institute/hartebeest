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
