// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/reply"
)

// The state-transition hook is a seam, not a policy. After a node answers, one hook
// may run; it has exactly two options:
//
//	pass      — do nothing, and the graph is followed as written;
//	instruct  — hand the node that just exited an instruction and let it answer again.
//
// It may not alter evidence, choose a different artifact, change the routing, or
// complete the step. A hook that could do any of those would be a second decision
// maker with no accountability, and the graph would stop being the contract.
const (
	// hookReplyValidator is the built-in hook every state runs when it names none.
	// It exists because six of one route's eight stops were the harness refusing a
	// correct answer for its form — an absent field, a missing bracket, an extra
	// field, a directory where a file was wanted — and every one of those messages
	// was already written, shown only to an operator hours later.
	hookReplyValidator = "reply-validator"

	// hookNone opts a state out of the judgment hook. It is spelled out rather
	// than left to an empty value, because a state that disables the seam should
	// say so. The deterministic reply-shape check still runs: a missing field is
	// a fact about the envelope, not a judgment about the work (#8382).
	hookNone = "none"

	// hookTransitionValidator names the model-backed occupant of the seat, when
	// the configuration declares one.
	hookTransitionValidator = "transition-validator"

	// maxHookInstructions bounds how often one visit may be re-asked. A hook that can
	// always instruct can hold a step open indefinitely, so the second option is
	// bounded: after this many, the refusal stands and the step stops as it would
	// have without the seam.
	maxHookInstructions = 2
)

// errSteerUnanswered marks a refusal whose steer never produced another turn:
// the session is gone, so waiting longer cannot help. The stop is classified as
// infrastructure and the run may relaunch the step once.
var errSteerUnanswered = errors.New("the steered turn never arrived")

// replyInstruction is what the agent is told. It names the refusal and the envelope,
// and it says which part was refused, so a model does not rewrite work that was fine.
func replyInstruction(stepID string, failure error) string {
	return fmt.Sprintf(`Your reply was refused: %v

Answer again with exactly one JSON object and nothing else:

{"version":1,"step":%q,"evidence":[{"name":"<the evidence this state requires>","artifact":"<path to the file that shows it>"}],"handoff":{"to":"<the state above that your evidence routes to>","for":"<the agent named for that state>","summary":"<what you established>"}}

Fix only what the refusal names. The artifacts you wrote are not in question; the reply envelope is.`, failure, stepID)
}

// validateReply applies the reply's own checks without keeping the parsed result, so
// a hook can see the same refusal the step would have stopped on.
func validateReply(object []byte, id string, state machine.State, target, instanceDir, runDir string, requireHandoff, terminal bool) error {
	if err := refuseDraft(object); err != nil {
		return err
	}
	_, rawHandoff, err := parseEvidence(object, id, state.Exit, target, instanceDir, runDir)
	if err != nil {
		return err
	}
	// The brief is part of the answer's shape, not a judgement about its content.
	// A machine that requires one and does not get it should say so to the agent
	// that wrote the reply, in the same sentence that names the fix (#8382).
	handoff, err := parseHandoff(rawHandoff, resolveInRoots(runDir, instanceDir))
	if err != nil {
		return err
	}
	return requireBrief(requireHandoff, handoff, terminal)
}

// reaskInvalidReply runs the reply-validator seam: when the answer's SHAPE fails
// validation, the validator's own sentence is delivered to the instance and the next
// answer is read, up to maxHookInstructions times. It runs even for a state that
// disables the judgment hook (#8382): a shape refusal is deterministic and its
// sentence names the fix, while whether a well-formed answer MEETS the state remains
// a judgement the declared hook owns. A delivery that fails ends the attempt — the
// instruction is recorded as undelivered rather than silently retried, because a
// refusal nobody received is the condition the seam exists to remove.
func reaskInvalidReply(ctx context.Context, source *reply.HTTP, client sessionClient, raw []byte, since string,
	id, current string, state machine.State, target, instanceDir, runDir string,
	journal *Journal, entry Entry, judge func([]byte) (*TransitionValidatorDecision, error), requireHandoff, terminal bool) ([]byte, error) {
	for attempt := 1; attempt <= maxHookInstructions; attempt++ {
		object, err := reply.ExtractObject(raw)
		if err == nil {
			err = validateReply(object, id, state, target, instanceDir, runDir, requireHandoff, terminal)
		}
		text := ""
		switch {
		case err != nil:
			// The answer cannot be read at all: the deterministic validator's own
			// sentence is the most useful thing anyone can say about it, and a judge is
			// not asked to adjudicate a reply that does not parse.
			text = replyInstruction(id, err)
		case judge != nil:
			// The answer is mechanically sound, so the only question left is the one a
			// judge can answer: does it meet what this state requires?
			decision, decisionErr := judge(raw)
			if decisionErr != nil {
				// A judge that cannot answer must not block a step whose answer already
				// passed the checks; the seam exists to help, not to gate. But a seam that
				// fails silently is indistinguishable from a state that named none, which
				// is how this one ran for its whole life without launching: the judge's
				// failure is on the record even though the step proceeds.
				failed := entry
				failed.Outcome = "hook-failed"
				failed.Evidence, failed.Artifacts, failed.Handoff, failed.Steer = nil, nil, nil, nil
				failed.Reason = decisionErr.Error()
				failed.At = time.Now().UTC().Format(time.RFC3339Nano)
				_ = journal.Append(failed)
				return raw, nil
			}
			if decision == nil || decision.Decision != transitionValidatorInstruct {
				return raw, nil
			}
			text = decision.Instruction
			entry.Reason = decision.Reason
		default:
			return raw, nil
		}
		inboxID, serr := client.steer(ctx, text)
		record := entry
		record.Outcome = "steer"
		record.Evidence = nil
		record.Artifacts = nil
		record.Handoff = nil
		if record.Reason == "" && err != nil {
			record.Reason = err.Error()
		}
		record.Steer = &SteerRecord{
			SessionID: client.SessionID, InboxID: inboxID,
			TextDigest: digestOfText(text), Hook: hookReplyValidator,
			Delivered: serr == nil,
		}
		if serr == nil {
			record.Steer.Text = capForRecord(text)
		} else {
			record.Steer.Reason = serr.Error()
		}
		record.At = time.Now().UTC().Format(time.RFC3339Nano)
		if appendErr := journal.Append(record); appendErr != nil {
			return raw, nil
		}
		if serr != nil {
			return raw, nil
		}
		// A refuse-and-re-ask must wait for the turn the steer produces. Reading
		// the newest turn again returns the refused answer, refuses it a second
		// time and stops a session that was still able to answer.
		next, nerr := source.NextAssistantAnswer(ctx, since)
		if nerr != nil {
			return next.Text, fmt.Errorf("%w: %v", errSteerUnanswered, nerr)
		}
		raw, since = next.Text, next.ID
	}
	return raw, nil
}

// capForRecord bounds the instruction kept in the journal. The digest is the
// identity; the text is the explanation, and a capped one is still an explanation.
func capForRecord(text string) string {
	if len(text) <= steerExcerpt {
		return text
	}
	return text[:steerExcerpt] + "…"
}
