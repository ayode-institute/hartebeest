// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

// maxEvidenceBytes bounds one step's evidence object.
const maxEvidenceBytes = 1 << 20

// maxArtifactBytes bounds one evidence artifact.
const maxArtifactBytes = 1 << 30

// EvidenceItem names one artifact a step produced.
type EvidenceItem struct {
	Name     string `json:"name"`
	Artifact string `json:"artifact"`
}

// Evidence is the step reply contract: the state's exit names, each with the
// artifact that shows it.
type Evidence struct {
	Version  int            `json:"version"`
	Step     string         `json:"step"`
	Evidence []EvidenceItem `json:"evidence"`
	// Handoff is the brief this step leaves for the phase its evidence routes
	// to. Absent means no brief; present means a bounded one (see handoff.go).
	Handoff json.RawMessage `json:"handoff,omitempty"`
}

// parseEvidence decodes one evidence object and binds every artifact to its
// digest. All names in the state's exit list must appear exactly once; a
// missing or invented name stops the route.
func parseEvidence(object []byte, stepID string, exit []string, target string, roots ...string) ([]EvidenceRecord, json.RawMessage, error) {
	if len(object) == 0 || len(object) > maxEvidenceBytes {
		return nil, nil, fmt.Errorf("%w: step %s evidence is empty or exceeds %d bytes", ErrExecution, stepID, maxEvidenceBytes)
	}
	var evidence Evidence
	decoder := json.NewDecoder(bytes.NewReader(object))
	// Unknown fields are IGNORED, not refused. The envelope's job is to carry the
	// answer, and a missing required field is still a defect — version, step id,
	// every exit evidence name, its artifact and the brief are all checked below.
	// An extra field is noise: a reviewer whose step is *about* routing wrote the
	// verdict's `routing` into its reply as well, the decoder refused it, and a
	// review with one finding left died at the envelope after fifty minutes.
	// Refusing noise does not make the answer more correct; it only makes the
	// harness more expensive.
	if err := decoder.Decode(&evidence); err != nil {
		return nil, nil, fmt.Errorf("%w: step %s evidence: %v", ErrExecution, stepID, err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, nil, fmt.Errorf("%w: step %s evidence has trailing content", ErrExecution, stepID)
	}
	if evidence.Version != 1 || evidence.Step != stepID {
		return nil, nil, fmt.Errorf("%w: step %s evidence names version %d step %q", ErrExecution, stepID, evidence.Version, evidence.Step)
	}
	required := map[string]bool{}
	for _, name := range exit {
		required[name] = true
	}
	seen := map[string]bool{}
	for _, item := range evidence.Evidence {
		if !required[item.Name] || seen[item.Name] {
			return nil, nil, fmt.Errorf("%w: step %s reports evidence %q that the state does not require, or reports it twice", ErrExecution, stepID, item.Name)
		}
		seen[item.Name] = true
	}
	for name := range required {
		if !seen[name] {
			return nil, nil, fmt.Errorf("%w: step %s does not report required evidence %q", ErrExecution, stepID, name)
		}
	}
	records := make([]EvidenceRecord, 0, len(exit))
	for _, name := range exit {
		var artifact string
		for _, item := range evidence.Evidence {
			if item.Name == name {
				artifact = item.Artifact
				break
			}
		}
		resolved, err := resolveArtifact(artifact, target, roots...)
		if err != nil {
			return nil, nil, fmt.Errorf("step %s evidence %q: %w", stepID, name, err)
		}
		digest, size, err := fileDigest(resolved)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: step %s evidence %q: %v", ErrExecution, stepID, name, err)
		}
		// The draft marker is refused on the ARTIFACT, not only on the envelope.
		// A step that answers "merged" while its evidence file says `stage: draft`
		// and `mergeCommit: null` is a refusal wearing the shape of a result: the
		// #8426 merge was refused (P1: the reviewed head had moved) and the route
		// still counted the step complete and advanced to `published`. The
		// envelope carries names; the artifact carries the claim.
		body, err := os.ReadFile(resolved)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: step %s evidence %q: %v", ErrExecution, stepID, name, err)
		}
		if err := refuseDraft(body); err != nil {
			return nil, nil, fmt.Errorf("step %s evidence %q: %w", stepID, name, err)
		}
		records = append(records, EvidenceRecord{Name: name, Artifact: resolved, SHA256: digest, Bytes: size})
	}
	return records, evidence.Handoff, nil
}
