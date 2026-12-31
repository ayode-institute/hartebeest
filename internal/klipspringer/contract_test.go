// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package klipspringer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The vendored contract must be one this build can enforce. A keyword the
// validator refuses would make the published document aspirational.
func TestVendoredContractIsEnforceable(t *testing.T) {
	if _, err := runConfigContract(); err != nil {
		t.Fatalf("the vendored Klipspringer contract is not enforceable: %v", err)
	}
}

// Every option this package can emit must be declared by the vendored contract.
// The reverse direction — an option the contract declares that the encoder never
// emits — is benign, and is the publisher's side to guard.
func TestEveryEmittableOptionIsDeclared(t *testing.T) {
	dir := t.TempDir()
	absolute := func(name string) string { return filepath.Join(dir, name) }
	options := Options{
		Binary:           "klipspringer",
		ConfigPath:       absolute("config.json"),
		InstructionsPath: absolute("manifest.json"),
		StateRoot:        absolute("state"),
		SassabyRoot:      absolute("registry"),
		ProjectDirectory: dir,
		ReadyFile:        absolute("ready.json"),
		PromptFile:       absolute("prompt.txt"),
		Report:           absolute("report.json"),
		MCPWorktreePath:  absolute("mcp.json"),
		MCPAllowlistPath: absolute("mcp.allowlist.json"),
		TmpRoot:          absolute("tmp"),
		RegistryLeaf:     absolute("leaf"),
		IssueRef:         "owner/repo#1",
		Step:             "planned-1",
		StorageRoot:      absolute("storage"),
		StateDir:         absolute("state-dir"),
		LogDir:           absolute("log-dir"),
		AgentObserver:    true,
		ChildEnvironment: []string{"A=1"},
		ProviderID:       "modelrouter",
	}
	encoded, err := Encode(options)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	var document struct {
		Options map[string]any `json:"options"`
	}
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	parsed, err := runConfigContract()
	if err != nil {
		t.Fatal(err)
	}
	// Validate the document as a whole; the schema's additionalProperties:false
	// makes an undeclared option a failure, so this covers the direction that
	// matters.
	if failure := parsed.Validate(mustDocument(t, encoded)); failure != nil {
		t.Fatalf("Encode produced a document the contract refuses: %v", failure)
	}
	if len(document.Options) == 0 {
		t.Fatal("Encode produced an empty option set")
	}
}

// A document the contract does not accept is refused before a child is started,
// rather than after it fails to come up.
func TestValidateEnvelopeRefusesNonConformingDocuments(t *testing.T) {
	for name, body := range map[string]string{
		"undeclared option": `{"version":1,"options":{"no-such-option":"x"},"parameters":{}}`,
		"wrong type":        `{"version":1,"options":{"duration":"soon"},"parameters":{}}`,
		"wrong version":     `{"version":2,"options":{},"parameters":{}}`,
		"extra top-level":   `{"version":1,"options":{},"parameters":{},"surprise":true}`,
		"not an object":     `[]`,
	} {
		err := validateEnvelope([]byte(body))
		if err == nil {
			t.Fatalf("%s: a non-conforming envelope was accepted", name)
		}
		if !strings.Contains(err.Error(), "Klipspringer") {
			t.Fatalf("%s: the refusal does not name the contract: %v", name, err)
		}
	}
}

func mustDocument(t *testing.T, raw []byte) any {
	t.Helper()
	document, err := decodeDocument(raw)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return document
}

// The vendored file is the publisher's bytes, not a local edit. If it is
// replaced, the digest recorded in contract.go must move with it.
func TestVendoredContractIsThePublishedDigest(t *testing.T) {
	const published = "f7ad66d94aa549c13cbeae3561f2d2c6aed8d0792c68a2fe1f444c7344544be5"
	if got := sha256Hex(runConfigSchema); got != published {
		t.Fatalf("vendored contract digest = %s, want %s; update the digest in contract.go with the file", got, published)
	}
	if _, err := os.Stat("run-config.v1.schema.json"); err != nil {
		t.Fatalf("vendored contract is not checked in: %v", err)
	}
}

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
