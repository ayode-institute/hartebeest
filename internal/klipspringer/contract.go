// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package klipspringer

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/ayode-institute/hartebeest/internal/schema"
)

// runConfigSchema is Klipspringer's published run-config contract, vendored
// byte-for-byte from the component that enforces it:
//
//	internal/cli/runconfig.schema.json
//	sha256 593d2c4dd1eee00f9196b3c8baf784cb6cb2967dac0c21ab81f1b982a256b05a
//
// It is vendored rather than imported because Klipspringer cannot be a Go
// dependency of the component that launches it, and because generation must be
// deterministic and offline. The digest above is the link back to the publisher:
// when Klipspringer's table changes, this file is replaced deliberately and the
// digest is updated in the same commit, so a silent divergence is not possible.
//
//go:embed run-config.v1.schema.json
var runConfigSchema []byte

var (
	contractOnce sync.Once
	contract     *schema.Schema
	contractErr  error
)

// runConfigContract parses the vendored contract once.
func runConfigContract() (*schema.Schema, error) {
	contractOnce.Do(func() {
		contract, contractErr = schema.Parse("run-config.v1.schema.json", runConfigSchema)
	})
	return contract, contractErr
}

// validateEnvelope checks the document Hartebeest is about to hand Klipspringer
// against the contract Klipspringer actually enforces.
//
// This is the second statement of a contract that until now lived only in this
// package's Go: an option added here and not there, or a value of the wrong
// kind, would previously have been discovered by the child refusing to start.
func validateEnvelope(encoded []byte) error {
	parsed, err := runConfigContract()
	if err != nil {
		return fmt.Errorf("%w: the vendored Klipspringer contract is not enforceable: %v", ErrLaunch, err)
	}
	document, err := decodeDocument(encoded)
	if err != nil {
		return fmt.Errorf("%w: the launch envelope does not satisfy Klipspringer's run-config contract: it is not a JSON object: %v", ErrLaunch, err)
	}
	if failure := parsed.Validate(document); failure != nil {
		return fmt.Errorf("%w: the launch envelope does not satisfy Klipspringer's run-config contract: %s", ErrLaunch, failure)
	}
	return nil
}

// decodeDocument decodes one JSON object, keeping numbers exact so an integer
// option is not silently read as a float.
func decodeDocument(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var document any
	if err := decoder.Decode(&document); err != nil {
		return nil, err
	}
	if _, ok := document.(map[string]any); !ok {
		return nil, fmt.Errorf("not an object")
	}
	return document, nil
}

// ValidateVendoredContract reports whether this build can enforce the vendored
// Klipspringer contract. Launchers check it once at startup so a malformed
// vendor fails immediately and by name, rather than at the first Encode after a
// route has already begun.
func ValidateVendoredContract() error {
	_, err := runConfigContract()
	return err
}
