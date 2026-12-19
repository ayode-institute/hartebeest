// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package schema

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func parse(t *testing.T, body string) *Schema {
	t.Helper()
	parsed, err := Parse("test.schema.json", []byte(body))
	if err != nil {
		t.Fatalf("Parse(%s): %v", body, err)
	}
	return parsed
}

func validateJSON(t *testing.T, parsed *Schema, document string) *Failure {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(document))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("document %s: %v", document, err)
	}
	return parsed.Validate(value)
}

func TestRefusesAConstraintItCannotEnforce(t *testing.T) {
	// The whole point of the bound: a keyword this package does not implement
	// must never be ignored, because ignoring it reports success for a document
	// that was never checked.
	for _, body := range []string{
		`{"$ref":"#/definitions/x"}`,
		`{"not":{"type":"string"}}`,
		`{"patternProperties":{"^x":{"type":"string"}}}`,
		`{"uniqueItems":true}`,
		`{"exclusiveMinimum":1}`,
		`{"if":{"type":"object"},"then":{"required":["a"]}}`,
	} {
		_, err := Parse("test.schema.json", []byte(body))
		if err == nil {
			t.Fatalf("Parse(%s) accepted an unenforced constraint", body)
		}
		if !errors.Is(err, ErrSchema) {
			t.Fatalf("Parse(%s) error is not ErrSchema: %v", body, err)
		}
		if !strings.Contains(err.Error(), "unsupported schema keyword") {
			t.Fatalf("Parse(%s) error does not name the keyword: %v", body, err)
		}
	}
}

func TestAnyOfAcceptsExactlyOneAlternative(t *testing.T) {
	// A role-level envelope carries one of several artifacts and never two. Each
	// branch closes its own property set, so two artifacts match NO branch -- the
	// union is closed without a counting rule.
	body := `{"anyOf":[
		{"type":"object","required":["route.archived"],"properties":{"route.archived":{"type":"object"}},"additionalProperties":false},
		{"type":"object","required":["work.abandoned"],"properties":{"work.abandoned":{"type":"object"}},"additionalProperties":false}]}`
	parsed := parse(t, body)
	for _, document := range []string{`{"route.archived":{"delivered":true}}`, `{"work.abandoned":{"reason":"x"}}`} {
		if failure := validateJSON(t, parsed, document); failure != nil {
			t.Fatalf("anyOf refused %s: %v", document, failure)
		}
	}
	for _, document := range []string{`{}`, `{"route.archived":{},"work.abandoned":{}}`, `{"other":1}`} {
		if failure := validateJSON(t, parsed, document); failure == nil {
			t.Fatalf("anyOf accepted %s, which matches no single alternative", document)
		}
	}
}

func TestOneOfRefusesATwoWayMatch(t *testing.T) {
	parsed := parse(t, `{"oneOf":[{"type":"object"},{"required":["a"]}]}`)
	if failure := validateJSON(t, parsed, `{"a":1}`); failure == nil {
		t.Fatal("oneOf accepted a document matching two alternatives")
	}
	if failure := validateJSON(t, parsed, `{"b":1}`); failure != nil {
		t.Fatalf("oneOf refused a document matching one alternative: %v", failure)
	}
}

func TestUnionRefusesAnEmptyOrUnenforceableAlternative(t *testing.T) {
	for _, body := range []string{
		`{"anyOf":[]}`,
		`{"oneOf":[]}`,
		`{"anyOf":[{"$ref":"#/x"}]}`,
		`{"anyOf":[{"patternProperties":{"^x":{"type":"string"}}}]}`,
	} {
		if _, err := Parse("test.schema.json", []byte(body)); err == nil {
			t.Fatalf("Parse(%s) accepted an unusable union", body)
		}
	}
}

func TestBothUnionsComposeWithEachOther(t *testing.T) {
	// JSON Schema applies keywords conjunctively, so a node may carry both and a
	// document must satisfy both.
	parsed := parse(t, `{"anyOf":[{"type":"object"}],"oneOf":[{"type":"object"}]}`)
	if failure := validateJSON(t, parsed, `{}`); failure != nil {
		t.Fatalf("anyOf+oneOf refused an object satisfying both: %v", failure)
	}
}

func TestAcceptsAnnotationsWithoutEnforcing(t *testing.T) {
	parsed := parse(t, `{
		"$schema":"https://json-schema.org/draft/2020-12/schema",
		"$id":"https://example.test/x",
		"title":"t","description":"d","$comment":"c",
		"examples":[1],"default":null,
		"readOnly":true,"writeOnly":false,"deprecated":true,"format":"date",
		"type":"object"
	}`)
	if failure := validateJSON(t, parsed, `{}`); failure != nil {
		t.Fatalf("annotation-only schema refused a document: %v", failure)
	}
}

func TestRequiredPropertyIsNamedByPath(t *testing.T) {
	parsed := parse(t, `{
		"type":"object",
		"required":["delivery","checkpoint"],
		"properties":{
			"delivery":{"type":"string","enum":["code","none"]},
			"checkpoint":{"type":"string","pattern":"^[0-9a-f]{40}$"}
		}
	}`)
	failure := validateJSON(t, parsed, `{"checkpoint":"0123456789abcdef0123456789abcdef01234567"}`)
	if failure == nil {
		t.Fatal("a document missing a required property was accepted")
	}
	if failure.Path != "$" || !strings.Contains(failure.Expected, `"delivery"`) {
		t.Fatalf("failure does not name the missing property: %+v", failure)
	}

	failure = validateJSON(t, parsed, `{"delivery":"code","checkpoint":"not-a-sha"}`)
	if failure == nil {
		t.Fatal("a value violating pattern was accepted")
	}
	if failure.Path != "$.checkpoint" {
		t.Fatalf("failure path = %q, want $.checkpoint", failure.Path)
	}
	if !strings.Contains(failure.Expected, "matching") {
		t.Fatalf("failure does not state the expected shape: %+v", failure)
	}
}

func TestEnumConstAndTypes(t *testing.T) {
	parsed := parse(t, `{"type":["string","null"],"const":"code"}`)
	if failure := validateJSON(t, parsed, `"code"`); failure != nil {
		t.Fatalf("const match refused: %v", failure)
	}
	if failure := validateJSON(t, parsed, `null`); failure == nil {
		t.Fatal("const mismatch accepted")
	}
}

func TestIntegerIsNotNumber(t *testing.T) {
	integer := parse(t, `{"type":"integer"}`)
	if failure := validateJSON(t, integer, `3`); failure != nil {
		t.Fatalf("integer refused: %v", failure)
	}
	if failure := validateJSON(t, integer, `3.5`); failure == nil {
		t.Fatal("fractional value accepted as integer")
	}
	number := parse(t, `{"type":"number"}`)
	if failure := validateJSON(t, number, `3.5`); failure != nil {
		t.Fatalf("number refused: %v", failure)
	}
}

func TestArrayItemsAndBounds(t *testing.T) {
	parsed := parse(t, `{"type":"array","minItems":1,"maxItems":2,"items":{"type":"string"}}`)
	if failure := validateJSON(t, parsed, `[]`); failure == nil {
		t.Fatal("empty array accepted below minItems")
	}
	if failure := validateJSON(t, parsed, `["a","b","c"]`); failure == nil {
		t.Fatal("array accepted above maxItems")
	}
	failure := validateJSON(t, parsed, `["a",2]`)
	if failure == nil {
		t.Fatal("wrong item type accepted")
	}
	if failure.Path != "$[1]" {
		t.Fatalf("failure path = %q, want $[1]", failure.Path)
	}
}

func TestAdditionalPropertiesRefusalNamesTheDeclaredSet(t *testing.T) {
	parsed := parse(t, `{
		"type":"object",
		"properties":{"delivery":{"type":"string"}},
		"additionalProperties":false
	}`)
	failure := validateJSON(t, parsed, `{"delivery":"code","change.checkpointed.delivery":"code"}`)
	if failure == nil {
		t.Fatal("an undeclared property was accepted")
	}
	if failure.Path != "$.change.checkpointed.delivery" {
		t.Fatalf("failure path = %q", failure.Path)
	}
	if !strings.Contains(failure.Expected, `"delivery"`) {
		t.Fatalf("failure does not name the declared set: %+v", failure)
	}
}

func TestAdditionalPropertiesSchemaApplies(t *testing.T) {
	parsed := parse(t, `{"type":"object","additionalProperties":{"type":"string"}}`)
	if failure := validateJSON(t, parsed, `{"a":"x","b":"y"}`); failure != nil {
		t.Fatalf("conforming map refused: %v", failure)
	}
	if failure := validateJSON(t, parsed, `{"a":1}`); failure == nil {
		t.Fatal("non-conforming additional property accepted")
	}
}

func TestNumbersAndLengths(t *testing.T) {
	parsed := parse(t, `{"type":"object","properties":{
		"n":{"type":"number","minimum":1,"maximum":3},
		"s":{"type":"string","minLength":2,"maxLength":4}
	}}`)
	if failure := validateJSON(t, parsed, `{"n":0,"s":"ab"}`); failure == nil {
		t.Fatal("below minimum accepted")
	}
	if failure := validateJSON(t, parsed, `{"n":4,"s":"ab"}`); failure == nil {
		t.Fatal("above maximum accepted")
	}
	if failure := validateJSON(t, parsed, `{"n":2,"s":"a"}`); failure == nil {
		t.Fatal("below minLength accepted")
	}
	if failure := validateJSON(t, parsed, `{"n":2,"s":"abcde"}`); failure == nil {
		t.Fatal("above maxLength accepted")
	}
	if failure := validateJSON(t, parsed, `{"n":2,"s":"abc"}`); failure != nil {
		t.Fatalf("conforming document refused: %v", failure)
	}
}

func TestNestedObjectPathIsPrecise(t *testing.T) {
	parsed := parse(t, `{
		"type":"object",
		"properties":{"change":{"type":"object","required":["checkpointed"],"properties":{
			"checkpointed":{"type":"object","required":["delivery"],"properties":{"delivery":{"type":"string"}}}
		}}}
	}`)
	failure := validateJSON(t, parsed, `{"change":{"checkpointed":{}}}`)
	if failure == nil {
		t.Fatal("a nested required property was not enforced")
	}
	// The path names the object that lacks the property, not the document root:
	// that is the value a producer has to change.
	if failure.Path != "$.change.checkpointed" {
		t.Fatalf("failure path = %q, want the object carrying the missing property", failure.Path)
	}
	if !strings.Contains(failure.Expected, `"delivery"`) {
		t.Fatalf("failure does not name the nested property: %+v", failure)
	}
}

func TestMalformedSchemasAreRefused(t *testing.T) {
	for _, body := range []string{
		``,
		`[]`,
		`{"type":"widget"}`,
		`{"type":[]}`,
		`{"required":"delivery"}`,
		`{"pattern":"["}`,
		`{"minLength":-1}`,
		`{"enum":[]}`,
		`{"type":"object"} trailing`,
	} {
		if _, err := Parse("test.schema.json", []byte(body)); err == nil {
			t.Fatalf("Parse(%s) accepted a malformed schema", body)
		}
	}
}
