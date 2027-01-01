// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package router

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

// probeEvidenceRequirement evaluates the declarative "evidence" requirement.
// The machine names the evidence item and field to inspect; this package only
// knows how to resolve dotted JSON paths, compare values, compare against the
// worktree HEAD, and compare two evidence documents. No client artifact name or
// field name is hardcoded here.
func probeEvidenceRequirement(ctx context.Context, env Env, requirement machine.Requirement) error {
	document, err := newestDocument(env.History, requirement.Evidence)
	if err != nil {
		return fmt.Errorf("%s: %v", requirement.Evidence, err)
	}
	if document == nil {
		return fmt.Errorf("%s was not produced in this run", requirement.Evidence)
	}
	if requirement.ArrayField != "" {
		raw, lookupErr := lookup(document, requirement.ArrayField)
		if lookupErr != nil {
			return fmt.Errorf("%s.%s: %v", requirement.Evidence, requirement.ArrayField, lookupErr)
		}
		list, ok := raw.([]any)
		if !ok {
			return fmt.Errorf("%s.%s is %T, not an array", requirement.Evidence, requirement.ArrayField, raw)
		}
		if len(list) == 0 {
			return fmt.Errorf("%s.%s is empty; at least one element is required", requirement.Evidence, requirement.ArrayField)
		}
		for index, item := range list {
			where := fmt.Sprintf("%s.%s[%d].%s", requirement.Evidence, requirement.ArrayField, index, requirement.Field)
			value, lookupErr := lookup(item, requirement.Field)
			if lookupErr != nil {
				return fmt.Errorf("%s: %v", where, lookupErr)
			}
			if matchErr := checkEvidenceValue(ctx, env, requirement, where, value); matchErr != nil {
				return matchErr
			}
		}
		return nil
	}
	where := fmt.Sprintf("%s.%s", requirement.Evidence, requirement.Field)
	value, err := evidenceField(document, requirement.Evidence, requirement.Field)
	if err != nil {
		return fmt.Errorf("%s: %v", where, err)
	}
	return checkEvidenceValue(ctx, env, requirement, where, value)
}

// evidenceField reads one field from the newest evidence document. A document
// may carry the field at its root or one level down under its own evidence name;
// both shapes are in the repository's history.
func evidenceField(document any, evidence, field string) (any, error) {
	value, err := lookup(document, field)
	if err == nil {
		return value, nil
	}
	root, ok := document.(map[string]any)
	if !ok {
		return nil, err
	}
	nested, ok := root[evidence].(map[string]any)
	if !ok {
		return nil, err
	}
	return lookup(nested, field)
}

func renderEvidenceValue(value any) string {
	if encoded, err := json.Marshal(value); err == nil {
		return string(encoded)
	}
	return fmt.Sprintf("%v", value)
}

func checkEvidenceValue(ctx context.Context, env Env, requirement machine.Requirement, where string, value any) error {
	switch {
	case len(requirement.Equals) > 0:
		want, ok := decode(requirement.Equals)
		if !ok {
			return fmt.Errorf("%s equals is not valid JSON", where)
		}
		if !equal(value, want) {
			return fmt.Errorf("%s is %s, want %s", where, renderEvidenceValue(value), renderEvidenceValue(want))
		}
	case requirement.MatchesHead:
		head, err := currentWorktreeHead(ctx, env.Cwd)
		if err != nil {
			return fmt.Errorf("%s cannot compare to worktree HEAD: %v", where, err)
		}
		text, ok := value.(string)
		if !ok || text != head {
			return fmt.Errorf("%s is %s, want current worktree HEAD %q", where, renderEvidenceValue(value), head)
		}
	case requirement.MatchesEvidence != "":
		other, err := newestDocument(env.History, requirement.MatchesEvidence)
		if err != nil {
			return fmt.Errorf("%s: %v", requirement.MatchesEvidence, err)
		}
		if other == nil {
			return fmt.Errorf("%s compares against %s, which was not produced in this run", where, requirement.MatchesEvidence)
		}
		otherValue, err := evidenceField(other, requirement.MatchesEvidence, requirement.MatchesField)
		if err != nil {
			return fmt.Errorf("%s.%s: %v", requirement.MatchesEvidence, requirement.MatchesField, err)
		}
		if !equal(value, otherValue) {
			return fmt.Errorf("%s is %s, want %s.%s %s", where, renderEvidenceValue(value), requirement.MatchesEvidence, requirement.MatchesField, renderEvidenceValue(otherValue))
		}
	default:
		return fmt.Errorf("%s declarative evidence requirement has no comparison", where)
	}
	return nil
}

func currentWorktreeHead(ctx context.Context, cwd string) (string, error) {
	if strings.TrimSpace(cwd) == "" {
		return "", fmt.Errorf("the run records no working directory")
	}
	command := exec.CommandContext(ctx, "git", "-C", cwd, "rev-parse", "HEAD")
	output, err := command.Output()
	if err != nil {
		return "", fmt.Errorf("git rev-parse HEAD: %v%s", err, commandDetail(err))
	}
	head := strings.TrimSpace(string(output))
	if head == "" {
		return "", fmt.Errorf("git rev-parse HEAD returned no commit")
	}
	return head, nil
}
