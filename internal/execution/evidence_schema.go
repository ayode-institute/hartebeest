// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"github.com/ayode-institute/hartebeest/internal/route"
	"github.com/ayode-institute/hartebeest/internal/schema"
)

// The step contract has two halves, and this file is where each is enforced.
//
// ENTRY is checked before the agent is launched: the step declaration is the
// artifact that authorises what the step may require, so it is what an entry
// contract describes. A state whose declaration does not conform never starts,
// which is cheaper than starting it and refusing its output.
//
// EXIT is checked where the machine's own declared evidence shape is already
// checked — in the step, before the walk routes on it, so the agent can correct
// its reply within the same session instead of the route stopping one state
// later with the expensive work already done.
//
// Both are additive. An agent that declares no contract keeps exactly the
// behaviour it had before these nodes existed: a nil schema passes everything.

// validateStepEntry checks a state's step declaration against its agent's entry
// contract.
func validateStepEntry(entry *schema.Schema, entryPath, state string, step route.Step) error {
	if entry == nil {
		return nil
	}
	raw, err := json.Marshal(step)
	if err != nil {
		return fmt.Errorf("%w: state %s: step declaration cannot be rendered for its entry contract: %v", ErrExecution, state, err)
	}
	document, err := decodeContractDocument(raw)
	if err != nil {
		return fmt.Errorf("%w: state %s: step declaration is not a JSON object: %v", ErrExecution, state, err)
	}
	if failure := entry.Validate(document); failure != nil {
		return fmt.Errorf("%w: state %s agent %s: the step declaration does not satisfy its entry contract %s: %s; correct the route and re-plan",
			ErrExecution, state, step.Agent, entryPath, failure)
	}
	return nil
}

// validateEvidenceSchemas checks every artifact the step produced against its
// agent's exit contract.
func validateEvidenceSchemas(exit *schema.Schema, exitPath, stepID string, records []EvidenceRecord) error {
	if exit == nil {
		return nil
	}
	for _, record := range records {
		body, err := os.ReadFile(record.Artifact)
		if err != nil {
			return fmt.Errorf("%w: step %s evidence %q: %v", ErrExecution, stepID, record.Name, err)
		}
		document, err := decodeContractDocument(body)
		if err != nil {
			return fmt.Errorf("%w: step %s evidence %q is not a JSON object, so it cannot satisfy its exit contract %s: %v",
				ErrExecution, stepID, record.Name, exitPath, err)
		}
		if failure := exit.Validate(document); failure != nil {
			return fmt.Errorf("%w: step %s evidence %q (%s) does not satisfy its exit contract %s: %s; correct the artifact and submit again",
				ErrExecution, stepID, record.Name, record.Artifact, exitPath, failure)
		}
	}
	return nil
}

// decodeContractDocument decodes one JSON document for contract validation,
// keeping numbers exact so an integer is not silently read as a float.
func decodeContractDocument(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var document any
	if err := decoder.Decode(&document); err != nil {
		return nil, err
	}
	if _, ok := document.(map[string]any); !ok {
		return nil, fmt.Errorf("a contract describes a JSON object")
	}
	return document, nil
}

// exitContractFailure reports the first artifact that does not satisfy the exit
// contract, or nil when every artifact does.
func exitContractFailure(exit *schema.Schema, records []EvidenceRecord) *schema.Failure {
	if exit == nil {
		return nil
	}
	for _, record := range records {
		body, err := os.ReadFile(record.Artifact)
		if err != nil {
			return &schema.Failure{Path: record.Artifact, Found: "no readable artifact", Expected: "the artifact the exit contract describes"}
		}
		document, err := decodeContractDocument(body)
		if err != nil {
			return &schema.Failure{Path: record.Artifact, Found: "not a JSON object", Expected: "a JSON object matching the exit contract"}
		}
		if failure := exit.Validate(document); failure != nil {
			return failure
		}
	}
	return nil
}

// maxContractCorrections bounds the in-session correction. A step gets one pass
// plus this many corrections, then stops with the finding recorded.
const maxContractCorrections = 2

// correctionChannel is the seam the bounded correction loop needs.
type correctionChannel struct {
	parse        func(raw []byte) ([]EvidenceRecord, error)
	steer        func(text string) error
	read         func() ([]byte, error)
	onCorrection func(attempt int, failure *schema.Failure) error
}

// correctEvidence drives the bounded correction: validate, hand the diagnostic
// back, read the next answer, and repeat.
func correctEvidence(exit *schema.Schema, exitPath string, raw []byte, channel correctionChannel) ([]byte, error) {
	if exit == nil {
		return raw, nil
	}
	for correction := 0; ; correction++ {
		records, err := channel.parse(raw)
		if err != nil {
			return raw, nil
		}
		failure := exitContractFailure(exit, records)
		if failure == nil {
			return raw, nil
		}
		if correction >= maxContractCorrections {
			return raw, fmt.Errorf("%w: the step stopped after %d corrections: its exit does not satisfy the exit contract %s: %s",
				ErrExecution, maxContractCorrections, exitPath, failure)
		}
		steering := fmt.Sprintf("Your evidence does not satisfy the step's exit contract %s: %s. Correct the artifact and submit again.", exitPath, failure)
		if err := channel.steer(steering); err != nil {
			return raw, nil
		}
		if channel.onCorrection != nil {
			if err := channel.onCorrection(correction+1, failure); err != nil {
				return raw, err
			}
		}
		next, err := channel.read()
		if err != nil {
			return raw, nil
		}
		raw = next
	}
}
