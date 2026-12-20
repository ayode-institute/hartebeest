// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package router

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// commandDetail is a failed child's own words. Output() keeps the child's
// stderr on the ExitError, and a git query that fails because the directory is
// not a repository says so there; a probe that reports only the exit status
// hides the reason from the route's permanent ledger.
func commandDetail(err error) string {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return ""
	}
	const limit = 2000
	text := strings.TrimSpace(string(exit.Stderr))
	if text == "" {
		return ""
	}
	if len(text) > limit {
		text = "…" + text[len(text)-limit:]
	}
	text = strings.ReplaceAll(text, "\r", "")
	return ": " + strings.ReplaceAll(text, "\n", " | ")
}

// probeCheckoutPresent requires a checkout at the run's working directory. A
// worktree has a `.git` file rather than a directory, so both are accepted.
func probeCheckoutPresent(_ context.Context, env Env) error {
	if strings.TrimSpace(env.Cwd) == "" {
		return fmt.Errorf("the run records no working directory")
	}
	info, err := os.Stat(filepath.Join(env.Cwd, ".git"))
	if err != nil {
		return fmt.Errorf("%s is not a checkout: %v", env.Cwd, err)
	}
	if info.IsDir() {
		return nil
	}
	if info.Mode().IsRegular() {
		return nil
	}
	return fmt.Errorf("%s has an unrecognised .git entry", env.Cwd)
}

// probeCheckoutClean requires no uncommitted or untracked work in the checkout:
// an implementation that starts on top of someone's uncommitted edits cannot
// prove what its checkpoint commit contains.
func probeCheckoutClean(ctx context.Context, env Env) error {
	if strings.TrimSpace(env.Cwd) == "" {
		return fmt.Errorf("the run records no working directory")
	}
	command := exec.CommandContext(ctx, "git", "-C", env.Cwd, "status", "--porcelain")
	output, err := command.Output()
	if err != nil {
		return fmt.Errorf("could not read the checkout state: %v%s", err, commandDetail(err))
	}
	dirty := strings.TrimSpace(string(output))
	if dirty == "" {
		return nil
	}
	lines := strings.Split(dirty, "\n")
	if len(lines) > 5 {
		lines = append(lines[:5], fmt.Sprintf("… and %d more", len(lines)-5))
	}
	return fmt.Errorf("the checkout has %d uncommitted path(s): %s", len(strings.Split(dirty, "\n")), strings.Join(lines, ", "))
}

// probePlanApproved requires an approving plan-review verdict in the run's own
// evidence history. A state may not enter implementation on a plan the reviewer
// sent back, however the edge was declared.
//
// The approval signal is `verdict` (approve|request_changes|blocked). Older
// artifacts predate that field and carry `routing` instead, so `routing` is the
// fallback. The two are distinct: an all-editorial review is `verdict=approve`
// with `routing=decide`, because the decision owner still applies the wording
// corrections; a clean review is approve on both.
func probePlanApproved(_ context.Context, env Env) error {
	var artifact string
	for index := len(env.History) - 1; index >= 0; index-- {
		if env.History[index].Name == "plan-review.verdict" {
			artifact = env.History[index].Path
			break
		}
	}
	if artifact == "" {
		return fmt.Errorf("the run produced no plan-review.verdict")
	}
	document, err := readDocument(artifact)
	if err != nil {
		return fmt.Errorf("plan-review.verdict: %v", err)
	}
	value, err := lookup(document, "verdict")
	if err != nil {
		value, err = lookup(document, "routing")
		if err != nil {
			return fmt.Errorf("plan-review.verdict: %v", err)
		}
	}
	if text, ok := value.(string); !ok || text != "approve" {
		return fmt.Errorf("the plan-review verdict is %s, not approve", render(value))
	}
	return nil
}

// planRevisionsAllowed is how many times a route may return to planning after
// its initial plan. The plan reviewer's contract allows a plan a fixed number of
// revise cycles, but maxVisits bounds the visits to one state, not the
// plan -> review -> disposition cycle: a run can return to planning on every
// disposition without ever exhausting one state's budget. This bound makes the
// contract true of the machine and not only of prose.
//
// It is four, not two, on the evidence of 2026-12-12: every route that reached a
// third plan that night was converging — each review's findings were real, each
// revision closed them — and every one of them died at "the plan has used its two
// revise cycles" with a plan one wording pass from approval. The guard against
// thrash is the repeated-finding rule (the same id across two reviews routes to
// disposition), not the count: a count that stops converging work costs a whole
// route to save a plan.
const planRevisionsAllowed = 4

// routeCyclesAllowed is how many dispositions one route may spend. A disposition
// is where a review hands the decision owner a choice: revise the plan, fix the
// code, or end the route. Each one costs two agent sessions, and a route that
// keeps returning to a review instead of deciding is the shape that spent five
// routes and a hundred dollars on one change whose code never failed a review
// (2026-12-12). The cap does not stop a route from MOVING: it refuses only the
// edges that go back to planning or implementation, so accept, deliver and
// abandon stay open.
const routeCyclesAllowed = 6

// probeRouteCycleBudget refuses another loop once the route has spent its
// dispositions, and names the three exits that remain. It is a cost guard, not a
// quality one: the repeated-finding rule still decides whether a review is
// converging.
func probeRouteCycleBudget(_ context.Context, env Env) error {
	dispositions := 0
	for _, item := range env.History {
		if item.Name == "findings.disposed" {
			dispositions++
		}
	}
	if dispositions >= routeCyclesAllowed {
		return fmt.Errorf("the route has spent %d of its %d review cycles; a decision owner must accept the work, cut a new route, or abandon — another review cycle is not progress",
			dispositions, routeCyclesAllowed)
	}
	return nil
}

// probePlanRevisionBudget requires a return to planning to be inside that
// budget. The run's own evidence names every plan it accepted, so the count is
// the run's record: the first plan.accepted is the initial plan and each later
// one is a return to planning.
func probePlanRevisionBudget(_ context.Context, env Env) error {
	plans := 0
	for _, item := range env.History {
		if item.Name == "plan.accepted" {
			plans++
		}
	}
	if revisions := plans - 1; plans > 0 && revisions >= planRevisionsAllowed {
		return fmt.Errorf("the plan has used %d of its %d revise cycles; accept it or abandon the route",
			revisions, planRevisionsAllowed)
	}
	return nil
}

// probePlanCheck runs the project's own plan checker on the plan the step
// produced. A plan is a document full of citations — hashes, byte counts, shell
// blocks, paths — and a reviewer that checks them finds new drafting errors every
// round instead of judging the design. The project owns the syntax of its own
// plans; this probe only insists that the check exists and passes before the
// reviewer is asked.
func probePlanCheck(ctx context.Context, env Env) error {
	if strings.TrimSpace(env.Cwd) == "" {
		return fmt.Errorf("the run records no working directory")
	}
	script := filepath.Join(env.Cwd, "utility-scripts", "plan-check.sh")
	if info, err := os.Stat(script); err != nil || !info.Mode().IsRegular() {
		// A project with no checker is not a project refusing its own plan.
		return nil
	}
	var plan string
	for index := len(env.History) - 1; index >= 0; index-- {
		if env.History[index].Name == "plan.accepted" {
			plan = env.History[index].Path
			break
		}
	}
	if plan == "" {
		return fmt.Errorf("the run produced no plan.accepted")
	}
	command := exec.CommandContext(ctx, "bash", script, plan)
	command.Dir = env.Cwd
	output, err := command.CombinedOutput()
	if err == nil {
		return nil
	}
	message := strings.TrimSpace(string(output))
	if len(message) > 900 {
		message = message[:900] + "…"
	}
	return fmt.Errorf("the plan checker refused the plan: %s", message)
}

// probePlanReviewRouting requires a plan review that names an owner decision to
// route as one. A finding that asks the plan to choose between outcomes is not a
// correction the planner can patch: sent down "revise" it makes the choice itself,
// rewrites the sections around it, and the next review finds the new material
// wrong. The same defect produced a 247-line revision and three fresh findings
// while a 44-line revision of local corrections was approved.
func probePlanReviewRouting(_ context.Context, env Env) error {
	verdict, err := newestDocument(env.History, "plan-review.verdict")
	if err != nil || verdict == nil {
		return nil
	}
	root, ok := verdict.(map[string]any)
	if !ok {
		return nil
	}
	routing, _ := root["routing"].(string)
	if strings.TrimSpace(routing) != "revise" {
		return nil
	}
	findings, _ := root["findings"].([]any)
	var owners []string
	for _, entry := range findings {
		item, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if decision, _ := item["decision"].(string); decision == "owner" {
			id, _ := item["id"].(string)
			owners = append(owners, id)
		}
	}
	if len(owners) > 0 {
		return fmt.Errorf("the plan review routed revise while %d finding(s) need an owner decision: %s",
			len(owners), strings.Join(owners, ", "))
	}
	return nil
}

// probePlanReviewDecision is the other half: a review that routes to a decision
// when nothing needs deciding sends a local correction to the dispatcher, spends
// a revision the plan could have used, and ends in an abandonment that had no
// cause. A decide must carry at least one owner finding.
func probePlanReviewDecision(_ context.Context, env Env) error {
	verdict, err := newestDocument(env.History, "plan-review.verdict")
	if err != nil || verdict == nil {
		return nil
	}
	root, ok := verdict.(map[string]any)
	if !ok {
		return nil
	}
	if routing, _ := root["routing"].(string); strings.TrimSpace(routing) != "decide" {
		return nil
	}
	findings, _ := root["findings"].([]any)
	var local []string
	for _, entry := range findings {
		item, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		// `owner` needs a decision; `editorial` needs the owner to APPLY a wording
		// correction without spending a plan revision. Both are the decision owner's
		// to settle, so both justify a decide routing (finding taxonomy §3).
		if decision, _ := item["decision"].(string); decision == "owner" || decision == "editorial" {
			return nil
		}
		if id, _ := item["id"].(string); id != "" {
			local = append(local, id)
		}
	}
	if len(local) == 0 {
		return fmt.Errorf("the plan review routed decide with no findings to decide")
	}
	return fmt.Errorf("the plan review routed decide while every finding is one the planner can fix and none is a description-only correction: %s",
		strings.Join(local, ", "))
}

// probeDeliveryReason requires a delivery that did not open its pull request to
// say why. The artifact is what the disposition reads; one that records only
// opened:false leaves the decision to guess, and a guess is what a disposition is
// for avoiding.
func probeDeliveryReason(_ context.Context, env Env) error {
	document, err := newestDocument(env.History, "pull-request.opened")
	if err != nil || document == nil {
		return err
	}
	root, ok := document.(map[string]any)
	if !ok {
		return fmt.Errorf("pull-request.opened is not an object")
	}
	opened, _ := root["opened"].(bool)
	outcome, _ := root["outcome"].(string)
	if opened || (outcome != "" && outcome != "blocked") {
		return nil
	}
	// The artifact is written by the delivery agent, whose own precondition says it
	// names its BLOCKER. Reading only reason/blockedReason stopped a route whose
	// artifact carried `blocker` and a `blockers` array naming two real blockers:
	// the delivery explained itself and the route was suspended for giving no
	// reason (#8123). Accept the vocabulary the role uses, and a non-empty
	// blocker list, since an entry without a scalar `blocker` still says why.
	for _, field := range []string{"reason", "blockedReason", "blocker"} {
		if value, _ := root[field].(string); strings.TrimSpace(value) != "" {
			return nil
		}
	}
	if entries, ok := root["blockers"].([]any); ok && len(entries) > 0 {
		return nil
	}
	return fmt.Errorf("pull-request.opened records opened=false with no reason: a refused delivery must say why")
}

// probeDeliveryEvidence refuses a checkpoint that declares delivery: none while
// carrying the marks of a delivery. "none" is a claim that nothing is to be
// handed over; a branch, a checkpoint commit or a changed path in the same
// document is the opposite claim, and an archived edge that accepted both would
// file work that exists as work that does not.
// probeDeliveryOpened refuses the review edge when the delivery did not open a
// pull request. A review of a pull request that does not exist is not a review:
// on 2026-12-12 one route spawned TWELVE of them on nine refused deliveries, each
// reporting "no pull request exists to review", and the loop ended in an
// abandonment (recommendations §2.7a). The delivery already records why it could
// not open one; the disposition decides on that reason.
func probeDeliveryOpened(_ context.Context, env Env) error {
	document, err := newestDocument(env.History, "pull-request.opened")
	if err != nil || document == nil {
		return err
	}
	root, ok := document.(map[string]any)
	if !ok {
		return fmt.Errorf("pull-request.opened is not an object")
	}
	if opened, _ := root["opened"].(bool); opened {
		return nil
	}
	reason, _ := root["reason"].(string)
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "the delivery recorded no reason"
	}
	return fmt.Errorf("the delivery did not open a pull request (%s); route to the disposition, which decides on that reason, rather than reviewing nothing", reason)
}

// probeDeliveryCode and probeDeliveryNone are complementary: each admits only
// its exact declaration, so an absent, empty, padded or different value opens
// neither delivery edge.
func probeDeliveryCode(ctx context.Context, env Env) error {
	return probeDeliveryValue(ctx, env, "code")
}

func probeDeliveryNone(ctx context.Context, env Env) error {
	return probeDeliveryValue(ctx, env, "none")
}

func probeDeliveryValue(_ context.Context, env Env, wanted string) error {
	document, err := newestDocument(env.History, "change.checkpointed")
	if err != nil {
		return err
	}
	if document == nil {
		return fmt.Errorf("change.checkpointed.delivery is absent: change.checkpointed was not produced")
	}
	root, ok := document.(map[string]any)
	if !ok {
		return fmt.Errorf("change.checkpointed is not an object")
	}
	delivery, ok := root["delivery"].(string)
	if !ok || strings.TrimSpace(delivery) == "" {
		// The evidence document may BE the checkpoint, or it may be the step
		// packet that carries the checkpoint as a member. Both declare the same
		// delivery; a guard that read only the root refused a valid `code`
		// declaration that was one level down (#4117's implemented-3).
		if nested, nestedOK := root["change.checkpointed"].(map[string]any); nestedOK {
			delivery, ok = nested["delivery"].(string)
		}
	}
	if !ok || strings.TrimSpace(delivery) == "" {
		return fmt.Errorf("change.checkpointed.delivery is absent or not a non-empty string (got %v)", delivery)
	}
	if delivery != wanted {
		return fmt.Errorf("change.checkpointed.delivery is %q; this edge requires %q", delivery, wanted)
	}
	return nil
}

func probeDeliveryEvidence(_ context.Context, env Env) error {
	document, err := newestDocument(env.History, "change.checkpointed")
	if err != nil || document == nil {
		return err
	}
	root, ok := document.(map[string]any)
	if !ok {
		return fmt.Errorf("change.checkpointed is not an object")
	}
	delivery, _ := root["delivery"].(string)
	if strings.TrimSpace(delivery) != "none" {
		return nil
	}
	var marks []string
	for _, field := range []string{"branch", "checkpoint", "worktree"} {
		if value, _ := root[field].(string); strings.TrimSpace(value) != "" {
			marks = append(marks, fmt.Sprintf("%s %q", field, value))
		}
	}
	if paths, _ := root["changedPaths"].([]any); len(paths) > 0 {
		marks = append(marks, fmt.Sprintf("%d changed path(s)", len(paths)))
	}
	if len(marks) == 0 {
		return nil
	}
	return fmt.Errorf("change.checkpointed declares delivery: none but names %s: nothing to deliver means no branch, no commit and no changed path", strings.Join(marks, ", "))
}

// probeVerdictFindings requires a refusal to name what refused it. A review that
// returns blocked with no finding gives the disposition nothing to decide and no
// reviewer anything to act on: the record says a door shut and not why.
func probeVerdictFindings(_ context.Context, env Env) error {
	for _, name := range []string{"feature-review.verdict", "pull-request-review.verdict"} {
		document, err := newestDocument(env.History, name)
		if err != nil {
			return fmt.Errorf("%s: %v", name, err)
		}
		if document == nil {
			continue
		}
		root, ok := document.(map[string]any)
		if !ok {
			return fmt.Errorf("%s is not an object", name)
		}
		verdict, _ := root["verdict"].(string)
		if verdict != "blocked" && verdict != "request_changes" {
			return nil
		}
		raw, _ := root["findings"].([]any)
		if len(raw) == 0 {
			return fmt.Errorf("the %s verdict is %q with no finding: a refusal must name what refused it", name, verdict)
		}
		var incomplete []string
		for index, entry := range raw {
			item, ok := entry.(map[string]any)
			if !ok {
				incomplete = append(incomplete, fmt.Sprintf("#%d", index))
				continue
			}
			id, _ := item["id"].(string)
			failure, _ := item["failure"].(string)
			// The criterion is the one field a producer writes in its own spelling:
			// a review that said "resolution criterion" in the prose recorded it as
			// resolution_criterion, and a guard that reads one spelling refuses a
			// complete finding on the case of a key. Both spellings name the same
			// field; neither is a free-form alias for something else.
			criterion := ""
			for _, key := range []string{"resolution", "resolutionCriterion", "resolution_criterion"} {
				if value, _ := item[key].(string); strings.TrimSpace(value) != "" {
					criterion = value
					break
				}
			}
			if strings.TrimSpace(id) == "" || strings.TrimSpace(failure) == "" || strings.TrimSpace(criterion) == "" {
				incomplete = append(incomplete, valueOr(id, fmt.Sprintf("#%d", index)))
			}
		}
		if len(incomplete) > 0 {
			return fmt.Errorf("the %s verdict names %d finding(s) without an id, a failure or a resolution criterion (keys: id, failure, resolution or resolutionCriterion): %s",
				name, len(incomplete), strings.Join(incomplete, ", "))
		}
		return nil
	}
	return nil
}

func valueOr(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

// probeFindingsDisposed requires the disposition to name every finding of the
// review it is deciding. A decision that accepts a verdict without saying what it
// accepted has no memory: the next round reads the same findings as new work, and
// a convergence guard that counts finding ids never sees a repeat.
func probeFindingsDisposed(_ context.Context, env Env) error {
	disposed, err := newestDocument(env.History, "findings.disposed")
	if err != nil {
		return err
	}
	// Every review that can hand a disposition a finding is read: a plan that
	// came back with findings is decided by the same dispatcher, and a decision
	// that does not name them is the same silence.
	verdict, err := newestDocument(env.History,
		"plan-review.verdict", "feature-review.verdict", "pull-request-review.verdict")
	if err != nil {
		return err
	}
	if verdict == nil {
		// No review in this run's history: there is no finding list to itemise.
		return nil
	}
	wanted, err := findingIDs(verdict)
	if err != nil {
		return fmt.Errorf("the review verdict: %v", err)
	}
	named, err := disposedItems(disposed)
	if err != nil {
		return fmt.Errorf("findings.disposed: %v", err)
	}
	var missing []string
	for _, id := range wanted {
		item, ok := named[id]
		if !ok {
			missing = append(missing, id)
			continue
		}
		if strings.TrimSpace(item.disposition) == "" || strings.TrimSpace(item.reason) == "" {
			missing = append(missing, id+" (no disposition or reason)")
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("findings.disposed does not name %d of the review's %d finding(s): %s",
			len(missing), len(wanted), strings.Join(missing, ", "))
	}
	return nil
}

// newestDocument reads the newest artifact of the named evidence kinds, or nil
// when the history carries none of them.
func newestDocument(history []Evidence, names ...string) (any, error) {
	for index := len(history) - 1; index >= 0; index-- {
		for _, name := range names {
			if history[index].Name != name {
				continue
			}
			document, err := readDocument(history[index].Path)
			if err != nil {
				return nil, fmt.Errorf("%s: %v", name, err)
			}
			return document, nil
		}
	}
	return nil, nil
}

// findingIDs lists the finding ids one verdict recorded.
func findingIDs(document any) ([]string, error) {
	root, ok := document.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("the document is not an object")
	}
	raw, ok := root["findings"]
	if !ok || raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("findings is %T, not a list", raw)
	}
	ids := make([]string, 0, len(list))
	for index, entry := range list {
		switch item := entry.(type) {
		case string:
			ids = append(ids, item)
		case map[string]any:
			id, _ := item["id"].(string)
			if strings.TrimSpace(id) == "" {
				return nil, fmt.Errorf("finding %d has no id", index)
			}
			ids = append(ids, id)
		default:
			return nil, fmt.Errorf("finding %d is %T", index, entry)
		}
	}
	return ids, nil
}

// disposedItem is one finding's disposition as the dispatcher recorded it.
type disposedItem struct {
	disposition string
	reason      string
}

// disposedItems maps each finding id the disposition named to its decision.
func disposedItems(document any) (map[string]disposedItem, error) {
	items := map[string]disposedItem{}
	if document == nil {
		return items, nil
	}
	root, ok := document.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("the document is not an object")
	}
	raw, ok := root["findings"]
	if !ok || raw == nil {
		return items, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("findings is %T, not a list", raw)
	}
	for index, entry := range list {
		item, ok := entry.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("finding %d is %T, not an object", index, entry)
		}
		id, _ := item["id"].(string)
		if strings.TrimSpace(id) == "" {
			return nil, fmt.Errorf("finding %d has no id", index)
		}
		disposition, _ := item["disposition"].(string)
		reason, _ := item["reason"].(string)
		items[id] = disposedItem{disposition: disposition, reason: reason}
	}
	return items, nil
}

// PlanRevisionsAllowed reports the machine's plan-revision budget, so a caller
// that must spend it (a prompt fixture, an operator report) can ask instead of
// restating a number that is allowed to change.
func PlanRevisionsAllowed() int { return planRevisionsAllowed }
