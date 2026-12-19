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
	raw, err := json.Marshal(stepEntryDocument(step))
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

// exitEnvelope assembles the step's exit document: evidence name -> the
// artifact's own document.
//
// The contract describes this envelope, not one file. That is what lets it
// require segments together and close the set, which a per-file check cannot
// express: it can only say "each artifact conforms on its own".
func exitEnvelope(records []EvidenceRecord) (map[string]any, *schema.Failure) {
	envelope := make(map[string]any, len(records))
	for _, record := range records {
		if _, seen := envelope[record.Name]; seen {
			return nil, &schema.Failure{
				Path:     record.Name,
				Found:    "two artifacts claiming the same evidence name",
				Expected: "one artifact per evidence name",
			}
		}
		body, err := os.ReadFile(record.Artifact)
		if err != nil {
			return nil, &schema.Failure{Path: record.Name, Found: "no readable artifact", Expected: "a JSON object for this segment"}
		}
		document, err := decodeContractDocument(body)
		if err != nil {
			return nil, &schema.Failure{Path: record.Name, Found: "not a JSON object", Expected: "a JSON object for this segment"}
		}
		envelope[record.Name] = document
	}
	return envelope, nil
}

// stepEntryDocument renders the step declaration as the document an entry
// contract describes.
//
// It is built explicitly rather than by marshalling route.Step, because that
// type marks mcp, locks and spec omitempty: an absent key is not the same
// statement as an empty one, and a contract requiring mcp could never be
// satisfied by a step that legitimately declares none.
func stepEntryDocument(step route.Step) map[string]any {
	document := map[string]any{
		"agent":     step.Agent,
		"objective": step.Objective,
		"mcp":       append([]string{}, step.MCP...),
		"locks":     append([]string{}, step.Locks...),
		"spec":      nil,
	}
	if step.Spec != nil {
		document["spec"] = step.Spec
	}
	return document
}

// validateEvidenceSchemas checks the step's assembled exit against its agent's
// exit contract: one call, one failure at a precise nested path.
func validateEvidenceSchemas(exit *schema.Schema, exitPath, stepID string, records []EvidenceRecord) error {
	if exit == nil {
		return nil
	}
	envelope, failure := exitEnvelope(records)
	if failure == nil {
		failure = exit.Validate(envelope)
	}
	if failure != nil {
		return fmt.Errorf("%w: step %s: the step's exit does not satisfy its exit contract %s: %s; correct the artifact and submit again",
			ErrExecution, stepID, exitPath, failure)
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

// exitContractFailure reports why the step's assembled exit does not satisfy the
// contract, or nil when it does.
func exitContractFailure(exit *schema.Schema, records []EvidenceRecord) *schema.Failure {
	if exit == nil {
		return nil
	}
	envelope, failure := exitEnvelope(records)
	if failure != nil {
		return failure
	}
	return exit.Validate(envelope)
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
