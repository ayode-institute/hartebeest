<!--
© 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
SPDX-License-Identifier: MIT

Licensed under the MIT License. See LICENSE in the repository root.
https://ayode.institute
-->

# Hartebeest contributor instructions

Read README.md and docs/design.md. This is an independent public MIT project.
Keep private configuration, credentials, instruction snapshots and execution
records outside Git; examples and tests use generic names and synthetic values.

Hartebeest plans a route and sequences the steps; it does not own a model call, a
session or a session's evidence. Klipspringer owns execution and evidence, Blesbok
owns provider routing. Consume Klipspringer as a program through its CLI and ready
file — never import its `internal/` packages, and never re-implement Blesbok's
provider or selection semantics.

**One agent, one role definition.** A special agent reads the whole capability
catalog; an ordinary agent reads exactly one packet, its own. That split is
enforced by exact coverage, manifest role binding and directory containment, and it
is the point of the design: never widen it for convenience, never hand a step
another role's packet, and never inline instruction contents into the configuration.
Instruction material stays in packets that a generator produced; Hartebeest reads
them and refuses them, and never writes a manifest or computes a closure.

**Every role carries a contract.** One mission line in `role.md`, plus
`preconditions.md`, `postconditions.md` and `invariants.md` beside it. The mission is
derived from `role.md`, never duplicated; the packet declares the triple or none of
it; the catalog must carry the same bytes. A role whose preconditions cannot be met
is refused at plan time, and a step whose postconditions cannot be shown is never
advanced. Keep the sixteen missions disjoint — if a mission needs a sentence with "and also",
it is two roles or a machine state.

History, advice and guidance are three separate products and three separate roles:
the archivist records what happened, the advisor recommends what to change, the
curator keeps what must survive. A role that both records and recommends has
lost the evidence it is recommending from.

The catalog is derived, so it must be rebuilt when a role changes. `make check`
fails when the committed catalog and the role tree disagree — that is the check
working, not a flaky gate.

The `agents` object in the configuration stays byte-identical to Blesbok's schema;
Hartebeest's own nodes are removed by the launch projection.

Add no workflow knowledge to this repository: role names, skill paths and delivery
phases arrive through the configuration document and the state machine. A change
that hardcodes one repository's process is a defect, not a convenience.

Keep every refusal in docs/design.md implemented and tested, and keep its rule
number and the test name in agreement. The configuration document's accepted bytes
are authoritative for a run; never re-read a file that has already been validated.
Treat the route-planner's reply as untrusted data: strict decode, bounded size,
validated against the machine, and never interpolated into shell text.

Run `make check` before proposing a change. Tests must use no paid inference and no
network; a test that needs an agent session constructs a loopback fixture.

## Code retrieval

`.puku.json` selects the curated documentation and source paths for puku. A fresh
worktree has no index: run `./prepare-worktree.sh` to build or refresh it before
code retrieval, and `./prepare-worktree.sh --check` to verify it. When puku is
available, use its code-graph and search commands (`puku query
callers|affected|symbol|references|explain`, `lexical|exact|semantic|hybrid`)
to inspect callers and documentation. Verify cited files before relying on an
answer; puku is a static index, not proof of behaviour.

The route planner launch path runs top-level worktree preparation before planner
code retrieval or MCP startup: see “Route worktree preparation” in README.md and
docs/design.md. **Preparation is not a role hook:** special agents run no role
hooks, while #115 ordinary role hooks are unchanged.

`.agents/agents.json` declares the `puku` MCP server and permits it for `planner`,
`plan-reviewer`, `implementer` and `reviewer` with an object-form `mcp` entry
(`{"server": "puku", "allowedTools": ["*"]}`); a step may declare that permitted
server. Preparation also reports stack-graph readiness or unavailability. This
repository has no stack-graph provider, so puku provider status reports none.

## Workflow

Every change travels the same five steps: plan, plan review, implement, review,
merge. The normative description is [.agents/workflow.md](.agents/workflow.md);
the state machine is [.agents/machine.json](.agents/machine.json); this
repository's layout, commands and prerequisites are
[.agents/repository.md](.agents/repository.md).

Optional board automation is project-owned under
[.agents/board/](.agents/board/); it is disabled unless `transition-map.json`
sets `enabled: true`.

- A plan names its files, its proof and its non-goals. A plan that cannot name
  its proof is refused.
- `make check` green is the floor, not the proof: a behaviour change needs a test
  that fails without it.
- A review verdict is `approve`, `request_changes` or `blocked`, bound to a
  commit. A green check proves no behaviour.
- Only a reviewed, approved commit is merged to `main`. Never force-push `main`.
- Identity is the operator's own: `git` and `gh` resolve it. Never commit a
  token, a username or a credential.
