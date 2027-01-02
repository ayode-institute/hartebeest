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
	"strings"

	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/route"
	"github.com/ayode-institute/hartebeest/internal/router"
)

// stepPrompt is the exact input one step's agent receives: the objective, the
// state that must be left, the evidence that ends it, the brief its predecessor
// wrote for this phase, and the edges its result will choose between.
func stepPrompt(id, stateName string, step route.Step, state machine.State, document *machine.Machine, env router.Env, instanceDir, facts, background string, upstream []EvidenceRecord, brief *Handoff, convergence *ConvergenceRecord, resume string) []byte {
	env.Machine = document
	terminal := len(state.Next) == 0
	var builder strings.Builder

	builder.WriteString(step.Objective)
	builder.WriteString("\n\n---\n\n")
	fmt.Fprintf(&builder, "You are executing one step of an accepted route. Step %s is in state %q; you act as %q. ", id, stateName, step.Agent)
	builder.WriteString("Do the objective above and nothing else. A following step needs its own instance, so stop when this step's evidence exists.\n\n")
	fmt.Fprintf(&builder, "Write every artifact you produce in your instance directory: %s\n", instanceDir)
	builder.WriteString("A later step reads them there. Do not explore the run's own bookkeeping directories; the brief below tells you what matters.\n\n")

	if acceptsEvidence(state, "feature-review.verdict") {
		if plan := acceptedPlanPath(env.History); plan != "" {
			builder.WriteString("## Accepted plan\n\n")
			builder.WriteString("The accepted plan artifact is:\n\n")
			builder.WriteString(plan)
			builder.WriteString("\n\nRead it for the acceptance criteria and the decisions the plan settled. The brief is context; the plan is the record.\n\n")
		}
	}

	if strings.TrimSpace(resume) != "" {
		builder.WriteString(resume)
	}

	if strings.TrimSpace(background) != "" {
		builder.WriteString("## Background (the material this phase was chosen to read)\n\n")
		builder.WriteString(background)
		builder.WriteString("\n\n")
	}
	if strings.TrimSpace(facts) != "" {
		builder.WriteString("## Request facts\n\n")
		builder.WriteString(facts)
		builder.WriteString("\n\n")
	}
	if step.Spec != nil {
		renderFrozenSelection(&builder, step.Spec)
	}
	if brief != nil {
		renderBrief(&builder, brief)
	}
	if len(upstream) > 0 {
		builder.WriteString("## Evidence the previous step produced\n\n")
		for _, record := range upstream {
			fmt.Fprintf(&builder, "- %s: %s (sha256 %s, %d bytes)\n", record.Name, record.Artifact, record.SHA256, record.Bytes)
		}
		builder.WriteString("\n")
	}
	if convergence != nil {
		renderConvergence(&builder, convergence)
	}

	// The substrate is stated, not inferred. A live PR review spent 51 minutes
	// searching for the coordinator tool that posts a verdict, because its role
	// requires posting and this run supplies no coordinator. Saying what is
	// absent is cheaper than letting the agent look for it.
	builder.WriteString("## Substrate\n\n")
	builder.WriteString("This run supplies no coordinator MCP server and no board access. A development-silo deploy through the op-console MCP is permitted when your task objective or packet grants it; production deployment, posting a review and changing board status belong to the orchestrator. Supplied MCP tools are listed in the runtime's **Supplied MCP tools** inventory; call them through the runtime tool interface. If your role's procedure requires an MCP tool that this run did not supply, record that in your evidence and stop rather than searching for a tool this run did not supply, curling the MCP endpoint, or reading server source to reconstruct its protocol.\n\n")
	builder.WriteString("## How your result is routed\n\n")
	if terminal {
		builder.WriteString("This is the route's terminal state: nothing follows it, so this step leaves no handoff.\n\n")
	} else {
		builder.WriteString("This step does not decide where the route goes next. The router reads your evidence and takes exactly one of the edges below; an edge whose condition is unmet cannot be taken.\n\n")
		if promptHasPlanCheck(state.Next) {
			builder.WriteString("For a plan-check gate, the route gate runs the repository checker once on the final plan.accepted at entry and writes the authoritative steps/<step>/plan-check.result.json artifact. Agent plan-check.log and events.log PASS lines are advisory only and can never satisfy or be cited as authority for that gate.\n\n")
		}
		for _, edge := range state.Next {
			if edge.Suspend != nil {
				fmt.Fprintf(&builder, "- stay in %s (parked, no handoff) when %s", edge.To, renderGuards(edge.When))
				builder.WriteString("\n")
				continue
			}
			if len(edge.When) == 0 {
				fmt.Fprintf(&builder, "- -> %s (unconditional)", edge.To)
			} else {
				fmt.Fprintf(&builder, "- -> %s when %s", edge.To, renderGuards(edge.When))
			}
			// The agent is printed so the brief's `for` is copyable exactly; a
			// live run wrote "agent-planning (planner)" and was refused for it.
			if target, ok := document.States[edge.To]; ok {
				fmt.Fprintf(&builder, "  (agent: %s)", strings.Join(target.Agents, " | "))
			}
			builder.WriteString("\n")
			renderGates(&builder, edge, env)
		}
		builder.WriteString("\nA gate marked SHUT or UNVERIFIABLE closes its edge: the router enforces it at entry, and a shut door stops the route instead of re-routing. Check the gates before you write evidence that leads to one.\n\nIf your evidence satisfies no edge, the route stops. If it satisfies more than one, the route stops as ambiguous. Write evidence that says plainly which of these applies.\n\n")
	}

	builder.WriteString("This step is complete only when every required evidence item is produced and named:\n")
	for _, name := range state.Exit {
		fmt.Fprintf(&builder, "- %s\n", name)
	}
	builder.WriteString("\nWrite each artifact to a file, then answer with exactly one JSON object and nothing else:\n\n")
	renderEvidenceSchema(&builder, id, state.Exit, terminal)
	renderArtifactContract(&builder, state)

	builder.WriteString("Rules, all enforced:\n")
	builder.WriteString("- The object carries no member outside the schema, and version is 1.\n")
	fmt.Fprintf(&builder, "- step is exactly %q.\n", id)
	builder.WriteString("- Every evidence name above appears exactly once; an invented or missing name stops the route.\n")
	builder.WriteString("- Each artifact is an existing regular file inside this step's instance directory (copy it there if you wrote it elsewhere) or the target checkout.\n")
	if !terminal {
		targets := make([]string, 0, len(state.Next))
		for _, edge := range state.Next {
			if edge.Suspend != nil {
				continue
			}
			targets = append(targets, edge.To)
		}
		if len(targets) > 0 {
			fmt.Fprintf(&builder, "- The handoff must address the state your evidence routes to (%s), and `for` must be exactly one of the agent names printed for that state. A brief for a phase this evidence does not reach stops the route.\n", strings.Join(targets, ", "))
		} else {
			builder.WriteString("- A suspending edge leaves no next state to address and owes no handoff brief.\n")
		}
		fmt.Fprintf(&builder, "- The whole brief must be <= %d bytes, and that is the binding limit. Within it: summary <= %d chars, at most %d entries per list at %d characters each, at most %d artifact references. It is a brief, not a transcript.\n",
			maxHandoffBytes, maxHandoffSummary, maxHandoffEntries, maxHandoffEntryChars, maxHandoffReads)
	}
	builder.WriteString("- If the question tool refuses (it has no answer), record the blocker in your evidence and end the step; do not re-ask. Hartebeest will suspend the route at this step and the answer will return here.\n")
	builder.WriteString("- No prose, no code fence, no second object.\n")
	builder.WriteString("- That JSON object must be your FINAL assistant message. Do not end the step on a tool call: after the last tool result, send the JSON as your next and final message.")
	return []byte(builder.String())
}

// decisionSection states the authorised decision the operator supplied. The
// agent records it; it cannot invent authority beyond it. A decision scoped to
// one state is not rendered into another state's prompt.
func decisionSection(decision *DecisionRecord, state string) string {
	if decision == nil {
		return ""
	}
	if decision.State != "" && decision.State != state {
		return ""
	}
	var builder strings.Builder
	builder.WriteString("\n## Authorised decision\n\n")
	fmt.Fprintf(&builder, "Decision: %s\n", decision.Decision)
	if decision.CorrelationID != "" {
		fmt.Fprintf(&builder, "Correlation: %s\n", decision.CorrelationID)
	}
	if decision.Question != "" {
		fmt.Fprintf(&builder, "Question: %s\n", decision.Question)
	}
	if decision.Answer != "" {
		fmt.Fprintf(&builder, "Answer: %s\n", decision.Answer)
	}
	if decision.Outcome != "" {
		fmt.Fprintf(&builder, "Outcome: %s\n", decision.Outcome)
	}
	if decision.AuthorizedBy != "" {
		fmt.Fprintf(&builder, "Authorised by: %s\n", decision.AuthorizedBy)
	}
	if decision.Reason != "" {
		fmt.Fprintf(&builder, "Reason: %s\n", decision.Reason)
	}
	if decision.DecidedAt != "" {
		fmt.Fprintf(&builder, "Decided at: %s\n", decision.DecidedAt)
	}
	if decision.SupersededBy != "" {
		fmt.Fprintf(&builder, "Superseded by: %s\n", decision.SupersededBy)
	}
	if decision.IssueStatus != "" {
		fmt.Fprintf(&builder, "Issue status: %s\n", decision.IssueStatus)
	}
	builder.WriteString("\nRecord this decision in your evidence exactly as supplied. Do not widen it.\n")
	return builder.String()
}

func promptHasPlanCheck(edges []machine.Edge) bool {
	for _, edge := range edges {
		for _, requirement := range edge.Requires {
			if requirement.Check == "plan-check" {
				return true
			}
		}
	}
	return false
}

// renderGates states each entry precondition of one edge and whether it holds
// now. The agent chooses the evidence, so it is the agent that needs to know a
// gate is shut: the router enforces the requirement only after the step is done.
func renderGates(builder *strings.Builder, edge machine.Edge, env router.Env) {
	for _, status := range router.Explain(context.Background(), edge, env) {
		switch {
		case status.Satisfied:
			fmt.Fprintf(builder, "    gate OPEN: %s (%s)\n", status.Condition, status.Check)
		case status.Deferred:
			fmt.Fprintf(builder, "    gate DEFERRED: %s (%s): %s\n", status.Condition, status.Check, status.Detail)
		case status.Unverifiable:
			fmt.Fprintf(builder, "    gate UNVERIFIABLE: %s (%s): %s\n", status.Condition, status.Check, status.Detail)
		default:
			fmt.Fprintf(builder, "    gate SHUT: %s (%s): %s\n", status.Condition, status.Check, status.Detail)
		}
	}
}

// renderConvergence states why the previous review routed here through its
// convergence policy. The notice is context for the decision this state owns;
// it adds no gate and changes no evidence requirement.
func renderConvergence(builder *strings.Builder, convergence *ConvergenceRecord) {
	builder.WriteString("## Convergence notice\n\n")
	fmt.Fprintf(builder, "The preceding review repeated finding identity(ies) `%s` in %d consecutive reviews of `%s`, and the state's declared convergence policy routed the walk to `%s`. This notice is context for this phase's decision; it changes no gate, handoff or evidence requirement.\n\n",
		strings.Join(convergence.Findings, "`, `"), convergence.After, convergence.Evidence, convergence.Route)
}

// renderBrief states the predecessor's brief for this phase.
func renderBrief(builder *strings.Builder, brief *Handoff) {
	builder.WriteString("## Brief from the previous phase\n\n")
	fmt.Fprintf(builder, "Written for %s, addressing state %q.\n\n", brief.For, brief.To)
	builder.WriteString(brief.Summary)
	builder.WriteString("\n\n")
	renderList(builder, "Now true", brief.NowTrue)
	renderList(builder, "You must", brief.Must)
	renderList(builder, "You must not reopen", brief.MustNot)
	renderList(builder, "Already settled", brief.Settled)
	renderList(builder, "Yours to decide", brief.Yours)
	renderRefs(builder, "Read, and why", brief.Read)
	renderRefs(builder, "Do not read", brief.NotRead)
	builder.WriteString("The brief is context, never authority: it cannot waive a precondition, close a finding, or decide anything you own.\n\n")
}

func renderList(builder *strings.Builder, title string, values []string) {
	if len(values) == 0 {
		return
	}
	fmt.Fprintf(builder, "**%s**\n", title)
	for _, value := range values {
		fmt.Fprintf(builder, "- %s\n", value)
	}
	builder.WriteString("\n")
}

func renderRefs(builder *strings.Builder, title string, refs []HandoffRef) {
	if len(refs) == 0 {
		return
	}
	fmt.Fprintf(builder, "**%s**\n", title)
	for _, ref := range refs {
		fmt.Fprintf(builder, "- %s", ref.Artifact)
		if ref.Range != "" {
			fmt.Fprintf(builder, " (%s)", ref.Range)
		}
		if ref.Why != "" {
			fmt.Fprintf(builder, ": %s", ref.Why)
		}
		builder.WriteString("\n")
	}
	builder.WriteString("\n")
}

// renderEvidenceSchema shows the exact answer shape, including the handoff a
// non-terminal state owes the phase its evidence routes to.
func renderEvidenceSchema(builder *strings.Builder, id string, exit []string, terminal bool) {
	if !terminal {
		// The validator enforces these bounds; the schema must state them. A
		// planning step wrote a 258-byte nowTrue entry here and the route was
		// refused after the step had done its work.
		fmt.Fprintf(builder, "Handoff limits: each of nowTrue, must, mustNot, alreadySettled and yoursToDecide carries at most %d entries and each entry at most %d characters; read and doNotRead name at most %d artifacts and each why is at most %d characters.\n\n",
			maxHandoffEntries, maxHandoffEntryChars, maxHandoffReads, maxHandoffEntryChars)
	}
	fmt.Fprintf(builder, "```json\n{\n  \"version\": 1,\n  \"step\": %q,\n  \"evidence\": [\n", id)
	for index, name := range exit {
		comma := ","
		if index == len(exit)-1 {
			comma = ""
		}
		fmt.Fprintf(builder, "    {\"name\": %q, \"artifact\": \"<path to the file that shows it>\"}%s\n", name, comma)
	}
	builder.WriteString("  ]")
	if terminal {
		builder.WriteString("\n}\n```\n\n")
		return
	}
	builder.WriteString(",\n  \"handoff\": {\n")
	builder.WriteString("    \"to\": \"<the state above that your evidence routes to>\",\n")
	builder.WriteString("    \"for\": \"<exactly the agent named for that state above>\",\n")
	// Rendered from the constants so the example can never contradict the rule
	// above it. It did: the example said 1200 while the validator enforced 1000,
	// and a live delivery step spent an hour re-checking its own brief against
	// the two numbers before sending anything.
	fmt.Fprintf(builder, "    \"summary\": \"<=%d characters: what you established, for that phase\",\n", maxHandoffSummary)
	builder.WriteString("    \"nowTrue\": [\"what is now true because of this step\"],\n")
	builder.WriteString("    \"must\": [\"what that phase must satisfy\"],\n")
	builder.WriteString("    \"mustNot\": [\"what it must not reopen\"],\n")
	builder.WriteString("    \"read\": [{\"artifact\": \"<path>\", \"why\": \"<why>\", \"range\": \"<optional lines>\"}],\n")
	builder.WriteString("    \"doNotRead\": [{\"artifact\": \"<path>\", \"why\": \"<why>\"}],\n")
	builder.WriteString("    \"alreadySettled\": [\"a decision this phase must not relitigate\"],\n")
	builder.WriteString("    \"yoursToDecide\": [\"only what that phase legitimately owns\"]\n")
	builder.WriteString("  }\n}\n```\n\n")
}

// renderGuards states one edge's condition in the terms the agent must satisfy.
func renderGuards(guards []machine.Guard) string {
	parts := make([]string, 0, len(guards))
	for _, guard := range guards {
		if len(guard.Equals) > 0 {
			parts = append(parts, fmt.Sprintf("%s.%s equals %s", guard.Evidence, guard.Field, strings.TrimSpace(string(guard.Equals))))
			continue
		}
		values := make([]string, 0, len(guard.In))
		for _, value := range guard.In {
			values = append(values, strings.TrimSpace(string(value)))
		}
		parts = append(parts, fmt.Sprintf("%s.%s is one of [%s]", guard.Evidence, guard.Field, strings.Join(values, ", ")))
	}
	return strings.Join(parts, " and ")
}

// renderArtifactContract states what the router reads out of each artifact, at
// the top level of the document. A reviewer once produced a correct verdict —
// `request_changes`, `routing: "revise"`, eight findings — nested under
// `verdict`, and the route stopped because `routing` was somewhere the guard
// does not look. The edge conditions were printed; the artifact's own contract
// was not.
func renderArtifactContract(builder *strings.Builder, state machine.State) {
	type field struct {
		path    string
		values  []string
		targets map[string][]string
	}
	fields := map[string]map[string]*field{}
	order := []string{}
	for _, edge := range state.Next {
		for _, guard := range edge.When {
			if guard.Field == "" {
				continue
			}
			if fields[guard.Evidence] == nil {
				fields[guard.Evidence] = map[string]*field{}
			}
			item := fields[guard.Evidence][guard.Field]
			if item == nil {
				item = &field{path: guard.Field, targets: map[string][]string{}}
				fields[guard.Evidence][guard.Field] = item
				order = append(order, guard.Evidence+"\x00"+guard.Field)
			}
			values := []string{}
			if len(guard.Equals) > 0 {
				values = append(values, strings.TrimSpace(string(guard.Equals)))
			}
			for _, value := range guard.In {
				values = append(values, strings.TrimSpace(string(value)))
			}
			for _, value := range values {
				item.values = append(item.values, value)
				target := edge.To
				if edge.Suspend != nil {
					target = "park (stay in " + edge.To + ")"
				}
				item.targets[value] = append(item.targets[value], target)
			}
		}
	}
	if len(order) == 0 {
		return
	}
	builder.WriteString("\n## What the router reads from your artifacts\n\n")
	builder.WriteString("These fields are read from the **top level** of the artifact document. A field nested inside another object is not read, and the edge that needs it cannot fire.\n\n")
	for _, key := range order {
		parts := strings.SplitN(key, "\x00", 2)
		item := fields[parts[0]][parts[1]]
		fmt.Fprintf(builder, "- `%s` → `%s` (top level), one of: ", parts[0], item.path)
		seen := map[string]bool{}
		unique := []string{}
		for _, value := range item.values {
			if seen[value] {
				continue
			}
			seen[value] = true
			unique = append(unique, value)
		}
		for index, value := range unique {
			if index > 0 {
				builder.WriteString(", ")
			}
			targets := strings.Join(item.targets[value], ", ")
			// The value is the guard's RAW JSON: a boolean renders as `true`,
			// a string keeps its quotes. The declared type is named so a model
			// cannot copy a quoted boolean into the artifact (issue #8426's
			// api-checked step wrote "true" for a boolean guard).
			if kind := declaredType(state, parts[0], item.path); kind != "" {
				fmt.Fprintf(builder, "`%s` (%s) → %s", value, kind, targets)
				continue
			}
			fmt.Fprintf(builder, "`%s` → %s", value, targets)
		}
		builder.WriteString("\n")
	}
	builder.WriteString("\n")
}

// declaredType is the machine's declared JSON type for one artifact field.
func declaredType(state machine.State, artifact, field string) string {
	if contract, ok := state.Evidence[artifact]; ok {
		return contract[field]
	}
	return ""
}

func unquote(raw string) string {
	var value string
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return strings.Trim(raw, `"`)
	}
	return value
}

// acceptedPlanPath is the newest plan.accepted artifact in the run's evidence
// history. A step that must review or deliver against the accepted plan needs
// its path; the previous step's handoff is not a reliable carrier (FR-1: the
// implementation handoff listed only the superseded plan, and the feature
// review had to block).
func acceptedPlanPath(history []router.Evidence) string {
	for index := len(history) - 1; index >= 0; index-- {
		if history[index].Name == "plan.accepted" && strings.TrimSpace(history[index].Path) != "" {
			return history[index].Path
		}
	}
	return ""
}

// acceptsEvidence reports whether the state's exit contract names the evidence
// document. The feature-review state is the one that must judge against the
// accepted plan; the condition keeps the plan section out of the planning and
// plan-review prompts, where the newest plan may still be the one under review.
func acceptsEvidence(state machine.State, name string) bool {
	for _, evidence := range state.Exit {
		if evidence == name {
			return true
		}
	}
	return false
}

// renderFrozenSelection states the api-check selection this step must execute
// exactly (issue #8474). The plan froze it; the step does not choose, widen or
// narrow it, and the evidence must cite the same digest.
func renderFrozenSelection(builder *strings.Builder, spec *route.StepSpec) {
	builder.WriteString("## Frozen api-check selection\n\n")
	fmt.Fprintf(builder, "This step executes exactly the selection below; it is frozen into the accepted route (digest %s).\n\n", spec.Digest)
	fmt.Fprintf(builder, "- suites: %s\n", strings.Join(spec.Suites, ", "))
	fmt.Fprintf(builder, "- scenarios: %s\n", strings.Join(spec.Scenarios, ", "))
	if spec.Escalation != nil {
		fmt.Fprintf(builder, "- escalation: %s (%s)\n", spec.Escalation.To, spec.Escalation.Reason)
	}
	builder.WriteString("\nRun exactly these scenarios. A run that adds or drops one fails this step's gate: the exit evidence must record `selectionDigest` ")
	builder.WriteString(spec.Digest)
	builder.WriteString(" and the same scenario identities. Changing the selection is a repin with a reason, never a judgement inside this step.\n\n")
}
