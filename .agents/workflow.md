<!--
© 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
SPDX-License-Identifier: MIT

Licensed under the MIT License. See LICENSE in the repository root.
https://ayode.institute
-->

# Repository workflow

Every change in this repository travels the same five steps. The steps are roles,
not people: one agent or one operator may hold more than one of them, but each
step produces an artifact that lets the next step begin. Nothing advances on a
promise; it advances on the named artifact.

The machine in `machine.json` is the authority for the edges. This file explains
what the artifacts mean and what a reviewer may conclude from them.

The only terminal state is `closed`. `merged` is a step, never a terminal.
`disposition` is the holding state: a route that cannot achieve its goal enters
it for a decision. A route that is temporarily halted in its current state is
`suspended`; that is an execution status, not a state.

A route closes only when it has delivered, or when an authorised decision has
accepted a non-delivery outcome. The terminal's agent persists
`route.closed` with `outcome` and `delivered`; the writer refuses a completion
that has neither delivery nor authority.

## The steps

| State | Kind | Role | Produces | Moves to |
|---|---|---|---|---|
| `planned` | work | planner | `plan.accepted` | `plan-reviewed`, `disposition` |
| `plan-reviewed` | work | plan-reviewer | `plan-review.verdict` | `implemented`, `planned`, `disposition` |
| `implemented` | work | implementer | `change.checkpointed` | `reviewed`, `planned`, `disposition` |
| `reviewed` | work | reviewer | `change-review.verdict` | `merged`, `implemented`, `disposition` |
| `merged` | work | merger | `change.merged` | `closed`, `disposition` |
| `disposition` | holding | planner | `work.disposition` | `planned`, `implemented`, `closed` |
| `closed` | terminal | planner | `route.closed` | terminal |

A question refusal suspends the route at its current state. A larger blocker
enters `disposition`; if the disposition cannot decide, it too is suspended.
The answer or decision is logged in the route decision record and the journal,
then the route resumes. It never becomes terminal merely because it is waiting.

## 0. Route planning

The repository-owned `route-planner` turns the operator request into a route
through `machine.json`. It reads the machine, the agents and roles, this
workflow and `repository.md`. It never acts in a step. Its route starts at
`planned`; the five steps below are the walk it plans.

## 1. Plan

A fresh worktree has no puku index. Before the first step, run
`./prepare-worktree.sh` to build or refresh the index and report stack-graph
readiness or unavailability; `./prepare-worktree.sh --check` verifies the result
without building.

Turn one admitted issue or operator request into a bounded plan. Read the issue
in one pass. Inspect the code the change will touch. The plan names:

- the approach and the files it will change;
- the proof: the exact command and the observation that shows the change works,
  and the test that fails without it;
- what it will **not** do;
- the risks, and the acceptance criteria it answers.

A plan that cannot name its proof is refused, not guessed. The artifact is
`plan.accepted` with `status` `accepted` or `refused`; a refusal names the
unmet condition and stops.

## 2. Plan review

Decide whether the plan can be executed as written. Two questions, both
mechanical:

```
BLOCK  iff  a named step cannot be executed with the named inputs
       OR   a named acceptance criterion cannot be decided as written
```

Everything else is editorial: the finding supplies the correction, and the
author applies it. A plan that needs a design decision is returned to the
planner; it is not decided by the reviewer.

The artifact is `plan-review.verdict` with `routing` `approve`, `revise`, or
`blocked`.

## 3. Implement

Implement exactly the approved plan. A fresh worktree has no puku index, so run
`./prepare-worktree.sh` before the first step to build or refresh it and report
stack-graph readiness or unavailability; `./prepare-worktree.sh --check` verifies
it. Run `make check`. Add the test the plan promised: it must fail without the
change and pass with it. Update the documentation the change makes untrue. Leave
one checkpoint commit.

The artifact is `change.checkpointed` with the commit, the command that ran and
its result. A green check is the floor, never the proof of behaviour.

## 4. Review

Judge the change against its plan at a named commit. Verify every acceptance
criterion against the tree, not against the author's summary. Record each
finding; then apply the blocking test.

The artifact is `change-review.verdict` with `verdict` `approve`,
`request_changes`, or `blocked`, bound to the reviewed commit.

## 5. Merge

Write the approved commit to `main`. Confirm that the commit being merged is the
commit that was reviewed, and that the pull request's checks are green. Merge
with the repository's convention, verify that `main` contains it, and delete the
branch.

The artifact is `change.merged` with `status` `merged` or `refused` and the
commit. A `merged` status moves the route to `closed` with
`outcome=delivered`; a `refused` status moves it to `disposition`. Never
force-push `main`, never merge an unapproved head, and never merge onto a base
you did not read.

## Role lifecycle

### Top-level pre-planning lifecycle

Before every planner launch, after the run directory exists, the harness runs
route worktree preparation in this order: validate the optional top-level
`environment.sh`, `init.sh` and `de-init.sh` at the worktree root; acquire the
preparation lock; source environment; verify config provenance; run init under
the lock; prepare and verify the puku index and provider state; check
planner-permitted MCP paths and puku MCP readiness; seed or validate the issue
`events.log`; and write and freeze the preparation record. Only then does it
construct the planner envelope and launch Klipspringer. Any P1–P10 refusal
aborts before planner launch and records kind `preparation` with its rule; an
absent optional script skips no deterministic verification.

The top-level delta and preparation-pinned `PUKU_HOME` apply to the planner and
every route launch, with ordinary role deltas and operator policy composed in
their documented order. Execution authenticates the frozen summary's run-input
record before the first visit. Top-level de-init runs once, best-effort and in a
fresh locked context, only when the machine reaches a terminal state; suspension
and resume do not run it, a run-directory marker prevents repetition, and its
failure is recorded rather than fatal.

**Config materialization boundary:** preflight verifies only a tracked-clean
route configuration or verified provenance. It never materializes configuration;
materialization of `agents/hartebeest.route-noentry.json` is the harness/Eland's
responsibility.

**Retirement boundary:** terminal-only top-level de-init is not worktree
retirement. The harness/Eland owns worktree-retirement cleanup.

**#115 boundary:** this top-level lifecycle is not a role hook. Planning and all
special agents run no role-packet lifecycle hooks; ordinary role hooks and their
#115 ordering, failure and per-visit de-init semantics are unchanged.

### Ordinary role packets

Ordinary work-role packets may declare optional `environment.sh`, `init.sh` and
`de-init.sh`. After step validation Hartebeest sources the environment in the
worktree, runs init, launches Klipspringer, stops the agent/MCP instance, runs
de-init and only then finalizes evidence. Source or init failure prevents
launch. A declared de-init runs with or without init, including after failed
init and every post-launch success, failure, timeout and cancel. It must tolerate
incomplete init; its failure is recorded, not fatal. Planning and special agents
run none of these role-packet scripts, while the planning launch path runs the
separate top-level preparation above.

The exported delta reaches launch, envelope child-environment, init and de-init
without changing Hartebeest's own environment. Harness- or operator-declared
names always win and refused names are journaled. Scripts are time-bounded and
their process groups are killed on timeout or cancellation. Journals keep exit
status, duration and SHA-256/byte-length stream records, never output text;
capture files are removed. Role scripts must be idempotent and lock shared work
such as a puku index refresh.

## Definition of done

A change is done when all of the following hold:

1. `make check` passes, and the exact command and its result are recorded.
2. At least one test fails without the change and passes with it. A change that
   cannot add such a test says why in the plan.
3. `README.md` and any interface documentation describe the behaviour as it now
   is.
4. No private citation appears in code, tests, documentation, a commit message,
   or a pull request: no issue number from another repository, no internal host,
   path, account, or ruling, and no credential.
5. The commit that is merged is the commit that was reviewed.

## The review record

Every finding carries:

| Field | Values |
|---|---|
| Class | `correctness`, `contract`, `security`, `authorization`, `data integrity`, `resource/performance`, `reliability/operability`, `docs accuracy`, `maintainability` |
| Evidence | `Demonstrated` (a reproduction, a test, or a code path that cannot produce the specified result), `Reasoned`, `Suspected`, `Unassessable` |
| Scope | `Introduced`, `Directly affected` (a named caller or consumer of a changed symbol), `Pre-existing` |
| Failure | what goes wrong, under what conditions |
| Pointer | the code path, reproduction, or test that shows it |
| Requirement | the agreed behaviour or constraint that is violated |
| Resolution | the observation that would close it |

```
BLOCK  iff  evidence is Demonstrated or Reasoned
       AND  scope is Introduced or Directly affected
       AND  (a named invariant of its class is violated, or a named case fails)
```

- `Suspected` never blocks; it becomes an investigation with an owner.
- `Unassessable` is a recorded gap. It is never a pass.
- `Pre-existing` is filed apart; it never blocks this change.
- `Maintainability` is recorded and never blocks.

A review is finished when no blocking finding is open, the last full pass opened
none, and every acceptance criterion is `PASS` or `DEFERRED` with an owner and a
trigger. `DEFERRED` is never `PASS`.

## Refusals

A refusal is a result, not a failure. Name the input that was refused and the
condition it did not meet. Never repair an input silently, never round an
undecidable request into scope, and never report a step complete that produced
no artifact.

## Identity and credentials

`git` and `gh` act as the operator who invoked them. A step never needs to
change the acting identity; if it seems to, stop and ask. Never write a
username, token, email, or account identifier into the repository, a commit
message, or a pull request.

## What this workflow does not cover

Releases and version tags, deployment, security reports (see `SECURITY.md`), and
licensing (see `LICENSE` and `THIRD-PARTY-NOTICES.txt`). Each has its own
document; do not infer them from this one.

## Reading order

1. `AGENTS.md` — the repository's own invariants, which this workflow never
   overrides.
2. `.agents/repository.md` — this repository's layout, commands, and
   prerequisites.
3. This file, then `machine.json`, then the role you are acting in.
