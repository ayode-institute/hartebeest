// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ayode-institute/hartebeest/internal/config"
	"github.com/ayode-institute/hartebeest/internal/klipspringer"
	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/reply"
)

// TransitionValidatorDecision is what the transition validator agent answers, and the only two shapes it
// may take: pass, or instruct the node that just exited to answer again.
type TransitionValidatorDecision struct {
	V           int    `json:"v"`
	Decision    string `json:"decision"`
	Reason      string `json:"reason"`
	Instruction string `json:"instruction"`
}

const (
	transitionValidatorPass     = "pass"
	transitionValidatorInstruct = "instruct"
)

// transitionValidatorPrompt is the whole input the judge receives. It is deliberately a
// document rather than a conversation: the answer, the requirement the state names,
// the artifacts the answer points at, and — when this is a re-ask — the instruction
// the node is answering. Nothing about the route, because the judge does not route.
func transitionValidatorPrompt(id, current, agent string, state machine.State, answer []byte, refusal error, evidence []EvidenceRecord) string {
	var builder strings.Builder
	builder.WriteString("You judge one state transition. Decide exactly one of two things:\n\n")
	builder.WriteString("  pass      — the answer meets what this state requires; the graph is followed as written\n")
	builder.WriteString("  instruct  — send this same node back to answer again, with the instruction you write\n\n")
	builder.WriteString("You may not choose a state, an agent or an outcome, cannot change evidence, and cannot\n")
	builder.WriteString("complete the step. An instruction is about the ANSWER, never the work: no new scope,\n")
	builder.WriteString("no different conclusion, no second opinion. Prefer pass.\n\n")

	fmt.Fprintf(&builder, "## The transition\n\nstep: %s\nstate: %s\nagent: %s\n\n", id, current, agent)

	builder.WriteString("## What this state requires\n\n")
	if len(state.Exit) == 0 {
		builder.WriteString("This state names no evidence of its own.\n\n")
	} else {
		for _, name := range state.Exit {
			fmt.Fprintf(&builder, "- %s\n", name)
		}
		builder.WriteString("\n")
	}

	if len(evidence) > 0 {
		builder.WriteString("## The evidence the answer reports\n\n")
		for _, record := range evidence {
			fmt.Fprintf(&builder, "- %s → %s\n", record.Name, record.Artifact)
		}
		builder.WriteString("\n")
	}

	if refusal != nil {
		fmt.Fprintf(&builder, "## The instruction this answer was answering\n\n%v\n\n", refusal)
	}

	builder.WriteString("## The answer\n\n```json\n")
	builder.Write(answer)
	builder.WriteString("\n```\n\n")

	builder.WriteString("## Your answer\n\nExactly one JSON object and nothing else:\n\n")
	builder.WriteString("{\"v\":1,\"decision\":\"pass\"|\"instruct\",\"reason\":\"<why, naming the artifact that shows the defect>\",\"instruction\":\"<only when instructing: what failed and what the next answer must satisfy>\"}\n")
	return builder.String()
}

// runTransitionValidator launches the transition validator agent for one transition and returns its
// decision. A configuration that declares no transition validator agent returns nil, and the
// caller keeps the deterministic validator: no judge is better than a judge nobody
// configured.
func runTransitionValidator(ctx context.Context, configuration *config.Config, options Options, planning planningRecord,
	runDir, instanceDir, leaf, issueRef, id, current, agent string, state machine.State,
	answer []byte, refusal error, evidence []EvidenceRecord) (*TransitionValidatorDecision, error) {
	role := configuration.TransitionValidatorAgent()
	if strings.TrimSpace(role) == "" {
		return nil, nil
	}
	packet, ok := configuration.Packet(role)
	if !ok {
		return nil, fmt.Errorf("%w: transition validator agent %q has no packet", ErrExecution, role)
	}
	directory := filepath.Join(instanceDir, "transition-validator")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("%w: transition validator directory: %v", ErrExecution, err)
	}
	promptPath := filepath.Join(directory, "prompt.txt")
	if err := os.WriteFile(promptPath, []byte(transitionValidatorPrompt(id, current, agent, state, answer, refusal, evidence)), 0o600); err != nil {
		return nil, fmt.Errorf("%w: transition validator prompt: %v", ErrExecution, err)
	}
	password := options.Password
	if password == "" {
		password = klipspringer.RandomSecret()
	}
	if password == "" {
		return nil, fmt.Errorf("%w: could not generate a session secret for the transition validator", ErrExecution)
	}
	report := options.Report
	if report == "" {
		report = planning.Report
	}
	launch := klipspringer.Options{
		Binary:           defaultName(options.Klipspringer, "klipspringer"),
		ConfigPath:       frozenPath(runDir, "agents.projection.json"),
		InstructionsPath: packet.ManifestPath(),
		StateRoot:        filepath.Join(directory, "klipspringer"),
		SassabyRoot:      planning.SassabyRoot,
		ProjectDirectory: planning.Cwd,
		ReadyFile:        filepath.Join(directory, "ready.json"),
		PromptFile:       promptPath,
		Report:           report,
		OpenCode:         options.OpenCode,
		Blesbok:          options.Blesbok,
		ProviderID:       options.ProviderID,
		RegistryLeaf:     leaf,
		IssueRef:         issueRef,
		Step:             id,
		AgentObserver:    true,
		LogPath:          filepath.Join(directory, "launch.log"),
		Env:              append([]string{"KLIP_OPENCODE_PASSWORD=" + password}, options.Env...),
		ReadyTimeout:     options.ReadyTimeout,
		TmpRoot:          options.TmpRoot,
		ChildEnvironment: options.ChildEnvironment,
	}
	applyLaunchEnvironments(&launch, launch.Env, planning.Preflight, planning.preflightDelta, nil)
	if strings.TrimSpace(planning.StorageRoot) != "" {
		stateDir := planning.StateDir
		if stateDir == "" && planning.IssueDir != "" {
			stateDir = filepath.Join(planning.IssueDir, "state")
		}
		launch.StorageRoot = planning.StorageRoot
		launch.StateDir = stateDir
		launch.LogDir = filepath.Join(runDir, "telemetry")
	}
	// The envelope is the launch: Klipspringer consumes a document, not arguments, so
	// the file has to exist before it is named. Writing the prompt and handing over a
	// path to a document nobody wrote is what this seam did in its first production
	// run — the launch refused with "invalid command arguments", and because a judge
	// that cannot answer must not block the step, every transition passed unjudged.
	envelope, err := klipspringer.Encode(launch)
	if err != nil {
		return nil, fmt.Errorf("%w: transition validator launch: %v", ErrExecution, err)
	}
	envelopePath := filepath.Join(directory, "launch.json")
	if err := os.WriteFile(envelopePath, envelope, 0o600); err != nil {
		return nil, fmt.Errorf("%w: transition validator launch record: %v", ErrExecution, err)
	}
	session, err := klipspringer.Launch(ctx, launch, envelopePath)
	if err != nil {
		return nil, err
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	stopErr := session.Stop(stopCtx)
	cancel()
	_ = stopErr
	source := &reply.HTTP{
		URL: session.URL, SessionID: session.SessionID, Password: password,
		IdleTimeout: options.IdleTimeout, MaxDuration: options.MaxDuration,
	}
	raw, err := source.LastAssistant(ctx)
	if err != nil {
		_ = session.ForceStop(5 * time.Second)
		return nil, err
	}
	return parseTransitionValidatorDecision(raw)
}

// parseTransitionValidatorDecision is the whole judgement contract in one place: version 1,
// one of two words, and an instruction only when instructing. Anything else is a
// refusal rather than a default, because a judge whose answer cannot be read must not
// be mistaken for a judge that passed.
func parseTransitionValidatorDecision(raw []byte) (*TransitionValidatorDecision, error) {
	var decision TransitionValidatorDecision
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &decision); err != nil {
		object, extractErr := reply.ExtractObject(raw)
		if extractErr != nil {
			return nil, fmt.Errorf("%w: the transition validator answered with %q", ErrExecution, truncateForError(raw))
		}
		if err := json.Unmarshal(object, &decision); err != nil {
			return nil, fmt.Errorf("%w: the transition validator's answer is not a decision: %v", ErrExecution, err)
		}
	}
	if decision.V != 1 {
		return nil, fmt.Errorf("%w: the transition validator answered version %d", ErrExecution, decision.V)
	}
	switch decision.Decision {
	case transitionValidatorPass:
		return &decision, nil
	case transitionValidatorInstruct:
		if strings.TrimSpace(decision.Instruction) == "" {
			return nil, fmt.Errorf("%w: the transition validator instructed without saying what to fix", ErrExecution)
		}
		return &decision, nil
	default:
		return nil, fmt.Errorf("%w: the transition validator answered %q; the only answers are pass and instruct", ErrExecution, decision.Decision)
	}
}

// truncateForError bounds an unparseable answer in a refusal message.
func truncateForError(raw []byte) string {
	text := strings.TrimSpace(string(raw))
	if len(text) <= 200 {
		return text
	}
	return text[:200] + "…"
}
