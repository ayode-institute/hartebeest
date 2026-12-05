// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCreateRefusesAStateRootInsideTheCheckout(t *testing.T) {
	checkout := t.TempDir()
	if _, err := Create(filepath.Join(checkout, "state"), checkout); err == nil {
		t.Fatal("a state root inside the checkout was accepted")
	}
	if _, err := Create(t.TempDir(), checkout); err != nil {
		t.Fatalf("an outside state root was refused: %v", err)
	}
}

func TestWriteRecordsDigestsAndReadRefusesTampering(t *testing.T) {
	directory, err := Create(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	input, err := directory.Write("machine.json", []byte(`{"version":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if input.SHA256 == "" || input.Bytes != int64(len(`{"version":1}`)) {
		t.Fatalf("input record is incomplete: %+v", input)
	}
	read, err := directory.Read("machine.json")
	if err != nil || string(read) != `{"version":1}` {
		t.Fatalf("read back: %q %v", read, err)
	}
	if _, err := directory.Write("nested/name.json", []byte("{}")); err == nil {
		t.Fatal("a path-shaped artifact name was accepted")
	}
	if err := directory.WriteManifest(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(directory.Path(), "inputs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.Inputs) != 1 || manifest.Inputs[0].Name != "machine.json" || len(manifest.Inputs[0].SHA256) != 64 {
		t.Fatalf("manifest does not index the artifact: %+v", manifest)
	}
	if err := os.WriteFile(filepath.Join(directory.Path(), "machine.json"), []byte(`{"version":2}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := directory.Read("machine.json"); err == nil {
		t.Fatal("a tampered artifact was read as if it matched its digest")
	}
}
