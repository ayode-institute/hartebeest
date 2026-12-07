// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/registry"
)

// jsonTags returns the JSON names a decoder reads out of a struct.
func jsonTags(value any) []string {
	names := []string{}
	var visit func(prefix string, t reflect.Type)
	visit = func(prefix string, t reflect.Type) {
		for index := 0; index < t.NumField(); index++ {
			field := t.Field(index)
			tag := strings.Split(field.Tag.Get("json"), ",")[0]
			if tag == "" || tag == "-" {
				continue
			}
			names = append(names, prefix+tag)
			if field.Type.Kind() == reflect.Struct {
				visit(prefix+tag+".", field.Type)
			}
		}
	}
	visit("", reflect.TypeOf(value))
	return names
}

func contains(haystack []string, needle string) bool {
	for _, item := range haystack {
		if item == needle {
			return true
		}
	}
	return false
}

// The reader may read fewer fields than the writer publishes, and may not read one the
// contract does not declare: an undeclared dependency is the silent break the contract
// exists to prevent.
func TestTheLivenessReaderReadsOnlyDeclaredFields(t *testing.T) {
	read := jsonTags(livenessRow{})
	for _, name := range read {
		component := strings.TrimPrefix(name, "sinceStart.")
		if contains(registry.LivenessFields, component) || contains(registry.SinceStartFields, component) {
			continue
		}
		t.Fatalf("the reader reads %q, which the consumer contract does not declare", name)
	}
	// And the fields a decision depends on must actually be read.
	for _, must := range []string{"ts", "verdict", "idleMs", "lastProgressAt"} {
		if !contains(read, must) {
			t.Fatalf("the reader ignores %q, which the decision needs", must)
		}
	}
	for _, must := range registry.SinceStartFields {
		if !contains(read, "sinceStart."+must) {
			t.Fatalf("the refusal cannot cite %q", must)
		}
	}
}

func TestTheSupervisionReaderReadsOnlyDeclaredFields(t *testing.T) {
	read := jsonTags(supervisionRow{})
	for _, name := range read {
		if !contains(registry.SupervisionFields, name) {
			t.Fatalf("the reader reads %q, which the consumer contract does not declare", name)
		}
	}
	if !contains(read, "alive") {
		t.Fatal("the reader ignores alive, which is the one field that decides")
	}
}

// A collection the harness consumes names its writer and its staleness, so a missing
// record names who did not write it rather than only what is absent.
func TestEveryConsumedCollectionNamesItsWriterAndStaleness(t *testing.T) {
	for _, collection := range registry.Consumed {
		if collection.Writer == "" || collection.Path == "" {
			t.Fatalf("collection %+v is anonymous", collection)
		}
		if collection.Every <= 0 || collection.StaleAfter <= collection.Every {
			t.Fatalf("%s has no usable staleness rule (%s / %s)", collection.Path, collection.Every, collection.StaleAfter)
		}
		if len(collection.Fields) == 0 {
			t.Fatalf("%s declares no fields", collection.Path)
		}
	}
}

// Every collection the harness consumes carries the same row header, so a row
// from a shared leaf can always name its issue, its writer and its instance
// without consulting another collection.
func TestEveryConsumedCollectionDeclaresTheRowHeader(t *testing.T) {
	for _, collection := range registry.Consumed {
		for _, name := range registry.HeaderFields {
			if !contains(collection.Fields, name) {
				t.Fatalf("%s does not declare the header member %q", collection.Path, name)
			}
		}
	}
}
