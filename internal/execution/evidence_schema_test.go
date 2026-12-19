// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/route"
	"github.com/ayode-institute/hartebeest/internal/schema"
)

func contractSchema(t *testing.T, body string) *schema.Schema {
	t.Helper()
	parsed, err := schema.Parse("contract.schema.json", []byte(body))
	if err != nil {
		t.Fatalf("Parse(%s): %v", body, err)
	}
	return parsed
}

func artifact(t *testing.T, dir, name, body string) EvidenceRecord {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return EvidenceRecord{Name: strings.TrimSuffix(name, ".json"), Artifact: path, Bytes: int64(len(body))}
}

// segment builds one evidence record under a chosen evidence name, which is what
// the exit contract keys its envelope by.
func segment(t *testing.T, dir, evidence, file, body string) EvidenceRecord {
	t.Helper()
	path := filepath.Join(dir, file)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return EvidenceRecord{Name: evidence, Artifact: path, Bytes: int64(len(body))}
}

// An agent that declares no contract must behave exactly as it did before the
// nodes existed. Both gates accept everything when the schema is absent.
func TestAbsentContractAcceptsEverything(t *testing.T) {
	if err := validateStepEntry(nil, "", "implemented", route.Step{Agent: "implementer"}); err != nil {
		t.Fatalf("no entry contract refused a step: %v", err)
	}
	if err := validateEvidenceSchemas(nil, "", "implemented-1", []EvidenceRecord{{Name: "x", Artifact: "/does/not/exist"}}); err != nil {
		t.Fatalf("no exit contract refused an artifact: %v", err)
	}
}

func TestEntryContractRefusesNonConformingDeclaration(t *testing.T) {
	entry := contractSchema(t, `{
		"type":"object",
		"required":["agent","objective"],
		"properties":{
			"agent":{"type":"string"},
			"objective":{"type":"string","minLength":1},
			"mcp":{"type":"array"},
			"locks":{"type":"array","maxItems":0},
			"spec":{"type":["object","null"]}
		},
		"additionalProperties":false
	}`)
	conforming := route.Step{Agent: "implementer", Objective: "implement the plan"}
	if err := validateStepEntry(entry, "contracts/implementer.entry.schema.json", "implemented", conforming); err != nil {
		t.Fatalf("a conforming declaration was refused: %v", err)
	}

	withLocks := route.Step{Agent: "implementer", Objective: "implement the plan", Locks: []string{"build:global"}}
	err := validateStepEntry(entry, "contracts/implementer.entry.schema.json", "implemented", withLocks)
	if err == nil {
		t.Fatal("a declaration requiring a lock the contract forbids was accepted")
	}
	if !errors.Is(err, ErrExecution) {
		t.Fatalf("error is not ErrExecution: %v", err)
	}
	for _, want := range []string{"implemented", "implementer", "contracts/implementer.entry.schema.json", "$.locks"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("diagnostic %q does not name %q", err.Error(), want)
		}
	}
}

// exitContract describes the step's WHOLE exit: one envelope keyed by evidence
// name, so it can require segments together and close the set.
const exitContract = `{
	"type":"object",
	"required":["change.checkpointed"],
	"properties":{
		"change.checkpointed":{
			"type":"object",
			"required":["delivery","checkpoint"],
			"properties":{
				"delivery":{"type":"string","enum":["code","none"]},
				"checkpoint":{"type":"string","pattern":"^[0-9a-f]{40}$"}
			},
			"additionalProperties":false
		}
	},
	"additionalProperties":false
}`

func TestExitContractRefusesNonConformingArtifact(t *testing.T) {
	exit := contractSchema(t, exitContract)
	dir := t.TempDir()

	conforming := segment(t, dir, "change.checkpointed", "good.json", `{"delivery":"code","checkpoint":"0123456789abcdef0123456789abcdef01234567"}`)
	if err := validateEvidenceSchemas(exit, "contracts/implementer.exit.schema.json", "implemented-1", []EvidenceRecord{conforming}); err != nil {
		t.Fatalf("a conforming artifact was refused: %v", err)
	}

	// The measured failure: the required field written under a literal dotted
	// key, which is exactly what four runs of one route did.
	wrongShape := segment(t, dir, "change.checkpointed", "dotted.json", `{"change.checkpointed.delivery":"code"}`)
	err := validateEvidenceSchemas(exit, "contracts/implementer.exit.schema.json", "implemented-1", []EvidenceRecord{wrongShape})
	if err == nil {
		t.Fatal("an artifact with the required property under a literal dotted key was accepted")
	}
	for _, want := range []string{"implemented-1", "change.checkpointed.delivery", "no such property", "contracts/implementer.exit.schema.json"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("diagnostic %q does not name %q", err.Error(), want)
		}
	}

	badValue := segment(t, dir, "change.checkpointed", "badenum.json", `{"delivery":"probable","checkpoint":"0123456789abcdef0123456789abcdef01234567"}`)
	if err := validateEvidenceSchemas(exit, "contracts/implementer.exit.schema.json", "implemented-1", []EvidenceRecord{badValue}); err == nil {
		t.Fatal("an out-of-enum value was accepted")
	}
}

func TestExitContractRefusesNonObjectArtifact(t *testing.T) {
	exit := contractSchema(t, exitContract)
	dir := t.TempDir()
	list := segment(t, dir, "change.checkpointed", "list.json", `[1,2,3]`)
	err := validateEvidenceSchemas(exit, "contracts/x.exit.schema.json", "step-1", []EvidenceRecord{list})
	if err == nil {
		t.Fatal("a non-object artifact was accepted")
	}
	if !strings.Contains(err.Error(), "not a JSON object") {
		t.Fatalf("diagnostic does not state why: %v", err)
	}
}

// The envelope must describe every segment the step produced. A later record is
// not skipped because an earlier one conformed.
func TestExitContractChecksEverySegment(t *testing.T) {
	exit := contractSchema(t, `{
		"type":"object",
		"required":["first","second"],
		"properties":{
			"first":{"type":"object","required":["ok"],"properties":{"ok":{"type":"boolean"}}},
			"second":{"type":"object","required":["ok"],"properties":{"ok":{"type":"boolean"}}}
		},
		"additionalProperties":false
	}`)
	dir := t.TempDir()
	first := segment(t, dir, "first", "first.json", `{"ok":true}`)
	second := segment(t, dir, "second", "second.json", `{"ok":"yes"}`)
	err := validateEvidenceSchemas(exit, "contracts/x.exit.schema.json", "step-1", []EvidenceRecord{first, second})
	if err == nil {
		t.Fatal("a later non-conforming segment was not checked")
	}
	if !strings.Contains(err.Error(), "second") {
		t.Fatalf("diagnostic does not name the failing segment: %v", err)
	}
}

// Two records claiming one evidence name would silently collapse into one
// envelope member, so the assembly refuses it instead.
func TestExitContractRefusesDuplicateEvidenceName(t *testing.T) {
	exit := contractSchema(t, exitContract)
	dir := t.TempDir()
	one := segment(t, dir, "change.checkpointed", "one.json", `{"delivery":"code","checkpoint":"0123456789abcdef0123456789abcdef01234567"}`)
	two := segment(t, dir, "change.checkpointed", "two.json", `{"delivery":"code","checkpoint":"0123456789abcdef0123456789abcdef01234567"}`)
	err := validateEvidenceSchemas(exit, "contracts/x.exit.schema.json", "step-1", []EvidenceRecord{one, two})
	if err == nil {
		t.Fatal("two artifacts claiming one evidence name were accepted")
	}
	if !strings.Contains(err.Error(), "one artifact per evidence name") {
		t.Fatalf("diagnostic does not say what is wrong: %v", err)
	}
}

// A required segment the step never produced is a failure of the envelope, not
// an empty pass.
func TestExitContractRefusesMissingRequiredSegment(t *testing.T) {
	exit := contractSchema(t, exitContract)
	if err := validateEvidenceSchemas(exit, "contracts/x.exit.schema.json", "step-1", nil); err == nil {
		t.Fatal("an empty exit was accepted against a contract that requires a segment")
	} else if !strings.Contains(err.Error(), `"change.checkpointed"`) {
		t.Fatalf("diagnostic does not name the missing segment: %v", err)
	}
}

// The measured failure end to end: the artifact does not conform, the agent is
// corrected in the live session, and the corrected artifact is accepted.
func TestCorrectEvidenceCorrectsInSession(t *testing.T) {
	exit := contractSchema(t, exitContract)
	dir := t.TempDir()

	turns := []string{"first", "second"}
	writeTurn := func(kind string) EvidenceRecord {
		body := `{"change.checkpointed.delivery":"code"}`
		if kind == "second" {
			body = `{"delivery":"code","checkpoint":"0123456789abcdef0123456789abcdef01234567"}`
		}
		return segment(t, dir, "change.checkpointed", kind+".json", body)
	}
	current := 0
	steers := []string{}
	recorded := []int{}
	corrected, err := correctEvidence(exit, "contracts/exit.json", []byte("first"), correctionChannel{
		parse: func(raw []byte) ([]EvidenceRecord, error) {
			return []EvidenceRecord{writeTurn(string(raw))}, nil
		},
		steer: func(text string) error {
			steers = append(steers, text)
			return nil
		},
		onCorrection: func(attempt int, failure *schema.Failure) error {
			recorded = append(recorded, attempt)
			return nil
		},
		read: func() ([]byte, error) {
			current++
			return []byte(turns[current]), nil
		},
	})
	if err != nil {
		t.Fatalf("correctEvidence: %v", err)
	}
	if len(steers) != 1 {
		t.Fatalf("steers = %d, want 1", len(steers))
	}
	if !strings.Contains(steers[0], "change.checkpointed.delivery") {
		t.Fatalf("the steer did not name the offending path: %q", steers[0])
	}
	if string(corrected) != "second" {
		t.Fatalf("accepted answer = %q, want the corrected one", corrected)
	}
	// A correction that is not recorded is indistinguishable from one that never
	// happened, so the journal seam is asserted here rather than assumed.
	if len(recorded) != 1 || recorded[0] != 1 {
		t.Fatalf("recorded attempts = %v, want [1]", recorded)
	}
}

// The loop is bounded and names the contract when it gives up.
func TestCorrectEvidenceStopsAfterTheBound(t *testing.T) {
	exit := contractSchema(t, exitContract)
	dir := t.TempDir()
	steers := 0
	_, err := correctEvidence(exit, "contracts/exit.json", []byte("first"), correctionChannel{
		parse: func([]byte) ([]EvidenceRecord, error) {
			return []EvidenceRecord{segment(t, dir, "change.checkpointed", "bad.json", `{}`)}, nil
		},
		steer: func(string) error { steers++; return nil },
		read:  func() ([]byte, error) { return []byte("again"), nil },
	})
	if err == nil {
		t.Fatal("an unrecoverable step was accepted")
	}
	if steers != maxContractCorrections {
		t.Fatalf("steers = %d, want %d", steers, maxContractCorrections)
	}
	if !strings.Contains(err.Error(), "contracts/exit.json") {
		t.Fatalf("the stop does not name the contract: %v", err)
	}
}

// No contract, no loop: the answer passes through untouched.
func TestCorrectEvidenceWithoutAContractDoesNothing(t *testing.T) {
	called := false
	corrected, err := correctEvidence(nil, "", []byte("as-is"), correctionChannel{
		parse:        func([]byte) ([]EvidenceRecord, error) { called = true; return nil, nil },
		steer:        func(string) error { called = true; return nil },
		read:         func() ([]byte, error) { called = true; return nil, nil },
		onCorrection: func(int, *schema.Failure) error { called = true; return nil },
	})
	if err != nil || string(corrected) != "as-is" || called {
		t.Fatalf("an absent contract ran the loop: corrected=%q err=%v called=%v", corrected, err, called)
	}
}

// An empty collection is present and empty, not absent. A contract that requires
// mcp or locks must be satisfiable by a step that legitimately declares none.
func TestEntryContractSeesEmptyCollections(t *testing.T) {
	entry := contractSchema(t, `{
		"type":"object",
		"required":["agent","objective","mcp","locks","spec"],
		"properties":{
			"agent":{"type":"string"},
			"objective":{"type":"string"},
			"mcp":{"type":"array","maxItems":0},
			"locks":{"type":"array","maxItems":0},
			"spec":{"type":["object","null"]}
		},
		"additionalProperties":false
	}`)
	step := route.Step{Agent: "implementer", Objective: "implement the plan"}
	if err := validateStepEntry(entry, "contracts/entry.json", "implemented", step); err != nil {
		t.Fatalf("empty collections were omitted instead of present: %v", err)
	}
	// The same contract still refuses a step that does declare a lock.
	if err := validateStepEntry(entry, "contracts/entry.json", "implemented", route.Step{
		Agent: "implementer", Objective: "x", Locks: []string{"build:global"},
	}); err == nil {
		t.Fatal("a declared lock was accepted by a contract that forbids it")
	}
}
