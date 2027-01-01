<!--
© 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
SPDX-License-Identifier: MIT

Licensed under the MIT License. See LICENSE in the repository root.
https://ayode.institute
-->

# Design

**Status: proposal for discussion, partially implemented.** Implemented and
tested: the configuration document, its instruction packets, and the capability
catalog derived from a role tree (`internal/config`, `internal/packet`,
`internal/catalog`, `cmd/hartebeest`). Everything else here is a plan; no package
or command below claims to exist yet.

## 1. Goal

Given one operator prompt and one configuration document, decide *who does what,
in what order, on what evidence* — and refuse a plan that cannot be walked.

```text
"Resolve issue #42 from repo"
        │
        ▼
  route-planner agent  ──reads──▶  state machine + the entire capability catalog
        │
        ▼
     route: [state₁:agent, state₂:agent, …]  ──validate──▶ accepted or refused
        │
        ▼
  one Klipspringer instance per step (later revision)
```

Hartebeest is deliberately narrow: it plans and it sequences. It does not call
models (Blesbok), does not own a session or its evidence (Klipspringer), and does
not know any repository-specific workflow. The workflow lives in a declarative
state machine, so the same binary serves any agent policy expressed in an
`agents.json`.

## 2. Vocabulary

| Term | Meaning |
| --- | --- |
| configuration document | A Klipspringer `agents.json` plus three Hartebeest-owned nodes: `special-agents`, `instructions`, `capabilities`. |
| special agent | A named role that delegates to an ordinary agent: `route-planner → {"agent": "<name>"}`. |
| packet | One agent's single role definition: a directory with `manifest.json` (Blesbok's version-1 schema) and the files it names. |
| catalog | The derived whole-fleet capability view the special agents read. |
| state machine | Declarative states, legal transitions, the agents each state admits, and the evidence a state must produce before the route may leave it. |
| route | One concrete walk through the machine, produced by the route-planner for one prompt. |
| step | One state instance in a route: its state, the agent that acts, the objective, and the exit evidence. |
| gate | The check that a step's declared exit evidence exists before the next step starts. |
| run | One `hartebeest plan` or `hartebeest run` invocation, with its own directory and journal. |

## 3. Configuration document

`providers` and `agents` are Klipspringer's and Blesbok's, unchanged. Hartebeest
adds exactly three nodes, and nothing inside `providers` or `agents` moves:

```json
{
  "special-agents": { "route-planner": {"agent": "route-planner"} },
  "instructions": {
    "orchestrator":            {"packet": "roles/orchestrator"},
    "implementer": {"packet": "roles/implementer"}
  },
  "capabilities": { "catalog": "catalog.json" }
}
```

| Node | Consumer | Reads |
| --- | --- | --- |
| `special-agents` | the special agent | the **entire catalog** |
| `instructions` | each ordinary agent | **one** role definition — its own packet |

The `agents` object staying byte-identical is what keeps §5's projection simple:
the projection deletes the three nodes Blesbok does not know and never rewrites
an agent.

### Implemented refusals

| Condition | Result |
| --- | --- |
| `special-agents` absent or empty | refused; `route-planner` is required |
| `route-planner.agent` names a key not in `agents` | refused, naming the value and the defined agents |
| unknown special agent (`assessor`) | refused, naming the key |
| unknown field inside a special agent (`prompt`) | refused, naming the field |
| `instructions` absent, or an entry names an undefined agent | refused, naming the orphan |
| an agent in `agents` has no instruction entry | refused: exactly one role definition per agent |
| `instructions.<agent>` without a `packet` path | refused |
| `capabilities` absent, or without a `catalog` path | refused |
| unknown top-level node, trailing JSON, empty document | refused |
| `providers` or `agents` absent/empty | refused (structural only; semantics are Blesbok's) |

Exact accepted bytes are retained (`Config.Raw()`), so a launch consumes the same
document that was validated. Provider/model resolution is *not* re-implemented
here: Blesbok's resolver remains the single authority, and Hartebeest delegates to
it before a launch (`blesbok -config … -resolve-choice -role …`).

The optional `mcp` node declares the servers a configuration knows and, on each
agent, the servers that agent may declare on a step together with each server's
tool allowlist:

```json
{
  "mcp": {
    "servers": {
      "ops-console": {"path": "tools/ops-console", "build": ["go", "build", "."]}
    }
  },
  "agents": {
    "implementer": {
      "mcp": [{"server": "ops-console", "allowedTools": ["build_stacks"]}]
    }
  }
}
```

Per-agent `mcp` entries are objects with exactly `server` and `allowedTools`.
`server` must exist in `mcp.servers` and may appear only once per agent.
`allowedTools` is either exactly `["*"]` or a non-empty list of unique exact
non-empty tool names; a mix of `"*"` with named tools is refused. Legacy string
entries are refused rather than converted. The permitted server set used by R10
route validation is derived from the `server` fields of these entries, so
existing route validation continues to require only server names. The launch
projection drops `mcp` at both levels because Blesbok's policy document declares
neither node. Each step launch instead writes a minimal per-step
`mcp.allowlist.json` containing only the selected role's allow permissions and
passes it to Klipspringer as `--mcp-allowlist`, so the runtime can grant the
allowed tools without exposing the configuration's MCP nodes to the projection.

## 4. Instruction references — settled: reference, never inline

### What the tree actually is (measured)

the role tree of a private adopter, measured on 2026-12-03:

| Artifact | Size | What it is |
| --- | --- | --- |
| whole tree | **7.0 MB**, 555 files, 9 roles | role-owned instruction trees |
| `implementer/` | 2.4 MB, 15 skills | one role |
| `*/manifest.json` | **654–1938 B** each | the launch packet, already in Blesbok's schema |
| `*/instruction-sources.json` | ~535 B each | the packet *selector*: role, skill, mode, procedure |
| `*/role.md` | 2.2–4.2 KB (28.9 KB for all nine) | responsibilities and restrictions |
| `*/instruction-dependencies.json` | 0.9–67 KB (163 KB total) | required-edge graph, not the closure |

A manifest is **generated, not authored**: `role_manifest.py --role … --skill …
--mode {startup,execute} --procedure …` computes the exact closure and writes a
packet. The in-tree `manifest.json` is the default skill's startup packet.

### Premise correction

Blesbok does not understand skills or tools. `grep -rn skill --include=*.go` over
Blesbok returns **zero** hits; its only instruction interaction is
`runstore.Snapshot` (`runstore/instructions.go:57-70`), which validates
`version/role/files/entrypoints` and hashes the bytes it copies. Klipspringer is
the same shape (`--instructions <manifest.json>`), and it takes the role **from
the manifest**, not from a flag. So the only channel either project accepts is
*the path to a manifest plus the files beside it*. Anything inlined would have to
be materialized back into exactly that before launch.

### The three options, and why the answer is "reference, but the right node"

**A. Reference the directory.** Refused: the directory is not the unit of truth.
It holds every skill (not just the selected one), the dependency graph, guidance,
`tools/` symlinks, and one default packet. Pointing Hartebeest at it would force
Hartebeest to compute the closure — re-implementing `role_manifest.py` and
re-deciding which skill a step uses. That is §5's duplication one layer up.

**B. Inline the contents in `agents.json`.** Refused:

- Klipspringer bounds each input and the combined accepted document at 8 MiB; one
  role is 2.4 MB and the tree is 7.0 MB, so inlining sits at the bound today and
  crosses it on the next skill.
- The planner cannot read it: 7 MB ≈ 1.75 M tokens.
- `agents.json` is the routing policy an operator diffs by eye and the file most
  likely to be pasted into a ticket; instruction prose would land in the most
  copied document in the deployment.
- It creates a second authority for a closure the packet generator produces and
  Blesbok re-hashes. Two validators for one artifact is drift, not safety.

**C. Another file.** Accepted, in its two useful forms:

- **C1 — the packet.** The per-role directory holding the generated
  `manifest.json`. Zero new formats, already validated by Blesbok, re-hashable at
  launch, and swappable for an execution packet later without a schema change.
- **C2 — the catalog.** A *small derived* document for the special agent: the
  nine role texts, their skill names, and their operations — tens of kilobytes,
  not megabytes. Generated by `hartebeest catalog build --agents <tree>`.

The inlining arguments that survive are answered more cheaply: *atomicity* ("one
document, one digest") is the packet's declared hashes plus the run directory's
recorded digests; *portability* is a packet copy into the run directory, which
`plan` can make when the operator asks.

### The isolation rule, and how it is enforced

"Special agents see the catalog, ordinary agents see one role definition" is only
true if it is checked. Three properties make it checkable, and all three are
implemented:

1. **Exact coverage.** Every agent in `agents` has exactly one `instructions`
   entry, and no entry may name an agent that does not exist.
2. **Role binding.** `manifest.role` must equal the key the packet is filed under.
   This is not cosmetic: Klipspringer takes the role from the manifest, so a
   mis-filed packet would launch implementer's model with orchestrator's
   instructions and no error anywhere.
3. **Containment.** Every declared source root and every declared file must
   resolve inside the packet's own directory, and every declared `sha256` must
   match the bytes on disk. A packet therefore cannot borrow another role's
   material, and a packet missing its `role.md` is refused because the binding
   would not be provable.

The catalog closes the same loop from the other side: it carries each agent's
`role.md` digest, and `Verify` refuses a catalog that omits an agent, invents one,
or was built from different role text than the packets carry.

### Catalog shape

```json
{
  "version": 1,
  "agents": [
    {
      "agent": "orchestrator",
      "mission": "Drive one admitted issue from planning to a running development deployment, delegating every unit of work and advancing only on recorded evidence.",
      "role": {"sha256": "…", "text": "# Conductor …"},
      "preconditions": {"sha256": "…", "text": "# Preconditions …"},
      "postconditions": {"sha256": "…", "text": "# Postconditions …"},
      "invariants": {"sha256": "…", "text": "# Invariants …"},
      "skills": ["github-issue-queue-resolve"],
      "callable": ["run-plan", "run-implementation", "deploy-development"]
    }
  ]
}
```

The mission is **extracted** from `role.md` — one line beginning `**Mission:**` —
never authored twice, so the catalog cannot disagree with the role document. The
three contract documents are required: a role without preconditions, postconditions
and invariants is refused at build time.

No paths: the configuration is the single source of where each packet lives, so a
catalog entry cannot disagree with it. `operations` (what the agent performs) and
`callable` (what it may invoke) come from the role tree's `tooling.json`, and are
empty when that file is absent. Skill *bodies* are deliberately excluded: choosing
which skill and which procedure is the packet generator's job, not the planner's.

### Role contract

Each role declares, and is bound by:

| Artifact | Question | Consumer |
| --- | --- | --- |
| one-line mission | why the role exists | planner: is this the right agent at all |
| `preconditions.md` | may the agent begin? | planner: is this step admissible *now*; launcher: refuse before work |
| `postconditions.md` | when is the work complete? | gate: is the step's evidence sufficient to advance |
| `invariants.md` | what may it tolerate while working? | gate: did the step bend something it may not |

Enforced in three places: the packet must declare the triple or none of it
(partial contracts are refused), the catalog must carry the same bytes, and
`catalog.VerifyContract` refuses a catalog built from different contract text than
the packets carry. Which roles exist — how many, their names and their missions — is the client's
declaration, recorded in that client's own instruction trees and configuration.
Hartebeest validates the *shape* of a contract and refuses a partial one; it never
carries a catalogue of anyone's roles, and no example here names a real agent.
The independently optional `environment.sh`, `init.sh` and `de-init.sh` files
travel in the same hashed packet but are process lifecycle scripts, not role
instructions or state-transition hooks.

## 5. D1 — settled: the projection

Blesbok strict-decodes the policy document into a struct with exactly two fields
and calls `DisallowUnknownFields` (`modelrouter/config.go:215-227`), and
Klipspringer passes that *same path* to Blesbok twice: `-resolve-choice`
(`internal/app/run.go:266`) and the gateway process (`internal/app/run.go:315`).
A document carrying `special-agents`, `instructions` or `capabilities` therefore
refuses at launch with `json: unknown field …`.

**Decision: project.** The operator's authored file keeps all three nodes;
Hartebeest writes a Blesbok-safe `agents.projection.json` (providers + agents
only) into the run directory, records both digests, and hands the projection to
Klipspringer. The strictness of both sibling projects stays untouched and the
linkage is auditable: a launch refuses if the projection is not the derived one.

Rejected: extending Blesbok to accept a node it does not use (its closed schema is
a feature), and splitting `special-agents` into a second file (contradicts the
single-document shape).

## 6. State machine

```json
{
  "version": 2,
  "id": "issue-delivery",
  "start": "triaged",
  "states": {
    "triaged": {
      "agents": ["dispatcher"],
      "next": [
        {"to": "planned", "when": [{"evidence": "issue.selected", "field": "selected", "equals": true}]},
        {"to": "disposition", "when": [{"evidence": "issue.selected", "field": "selected", "equals": false}]}
      ],
      "exit": ["issue.selected"]
    },
    "plan-reviewed": {
      "agents": ["agent-plan-reviewer"],
      "next": [
        {"to": "implemented", "when": [{"evidence": "plan-review.verdict", "field": "verdict", "equals": "approve"}],
         "requires": [{"condition": "agent-implementation:P1", "check": "plan-approved"},
                      {"condition": "agent-implementation:P2", "check": "checkout-present"}]},
        {"to": "planned", "when": [{"evidence": "plan-review.verdict", "field": "verdict", "equals": "request_changes"}]}
      ],
      "exit": ["plan-review.verdict"]
    }
  },
  "terminalStates": ["closed"],
  "holdingStates": ["disposition"],
  "onExhausted": "disposition",
  "maxVisits": 3
}
```

Rules:

- `start` and every edge target are declared states; `terminalStates` states declare no
  transitions; every declared state is reachable from `start`; every state can
  reach a terminal state (no dead ends).
- `agents` is the set of configuration agents a state admits. The machine
  constrains the *role*; the configuration supplies the *model*. A state naming an
  agent the configuration does not define is refused at plan time, not at step time.
- `exit` names the evidence a step must produce. A state with no exit evidence is
  refused: that would be an ungated transition.
- **`next` is a set of edges, not a list of successors.** An edge is a bare state
  name (unconditional) or an object with `to`, `when` and `requires`.
- **`when` is the machine's guard over the evidence a state just produced.** Each
  guard names an evidence item, a dotted field inside that artifact's JSON document,
  and the value (`equals`) or values (`in`) it must hold. Guards are machine-owned:
  a planner cannot invent, weaken or drop one.
- **A state branches on evidence or not at all.** A state that mixes guarded and
  unguarded edges is refused, because an unconditional edge always fires and every
  guarded edge beside it would be decoration. Two edges to the same state are
  refused, because the router could not choose between them.
- **`requires` is the target state's precondition, evaluated at entry.** `condition`
  names the agent that declares it (`agent-implementation:P2`), and `check` names a
  reviewed probe the router can decide. The provenance matters: an edge may not
  invent a precondition its agent does not declare.
- A requirement with `check: "evidence"` is a declarative assertion over the run's
  evidence history: `evidence` + dotted `field` compared to a JSON literal
  (`equals`), the current worktree HEAD (`matchesHead`), or another evidence field
  (`matchesEvidence`/`matchesField`), optionally applied to every element of an
  array (`arrayField`). The evidence names must be declared in some state's exit.
  A shut gate stops the route before the target state launches, so an incomplete
  handoff cannot spend reviewer work.
- `maxVisits` bounds loops, so a fix or revision cycle is expressible without
  permitting an unbounded route. It counts **completions** of a state, so
  `maxVisits: 6` allows the initial pass and five revisits.
- `toolTimeout` on a state is a positive Go duration bounding one open tool
  call for that state, overriding the runtime default (`--tool-timeout`, 1h).
  It is copied into `<state-dir>/progress.json` so semantic progress can allow
  a legitimate long suite while still stopping a wedged call.
- `mayAdvanceHead: true` on a work state permits a completed visit to move the
  worktree HEAD. Execution observes HEAD around each visit, refuses a change in
  a state without the declaration, and journals the exact before/after commits
  on the completed row. A resume refreshes frozen preparation to a new HEAD only
  when the journal records a chain of declared transitions from the frozen head
  to the current head; the refresh is journaled as `preparation.refreshed`.
  Unproven worktree drift remains a preflight `P3` refusal.
- **`budgets` declares client-owned step limits.** Each budget names a
  `targetStep` (a declared state), a positive `limit`, and optional
  `description` and `waivable` fields. Completed visits to `targetStep` are
  counted from its accepted exit evidence; an edge requirement
  `{"condition": "...", "check": "budget:<id>"}` refuses entry when completed
  visits reach `limit`. The router has no hardcoded step-budget constants and
  targets a state, not an agent name, because one agent may serve several states.
  Legacy probe names remain only for frozen pre-budget machine documents.
- **`requireHandoff` makes every non-terminal step leave a brief** for the phase
  its evidence routes to: what is now true, what that phase must satisfy, what it
  must not reopen, what to read and why. The brief is bounded (8 KiB, 1200-char
  summary, 12 entries per list, 8 artifacts) and must address the state the guard
  actually selects, for an agent that state admits — a brief nobody reads is a
  sign the stated outcome and the routing evidence disagree. It is data, never
  authority: it cannot waive a precondition or decide what the next phase owns.
- **`onExhausted` names the terminal a bounded loop leaves for.** When a state has
  used up `maxVisits`, the walk enters that terminal and runs it like any other
  state, so the run ends in a terminal *with* an outcome instead of halting with
  none. It must be a declared terminal; without it the bound stops the walk. A
  bound that exits into a non-terminal would only relocate the runaway.

Source: Hartebeest ships a default machine; an operator may supply another with
`--machine`. A supplied machine is validated by the same rules and its digest is
bound into the route (D2).

## 7. Route

A route is a **graph**, not a list of steps. The planner names the states in scope,
the agent and objective for each, and acknowledges the machine's edges among them;
it does not choose the path, because the path is not knowable until each state has
produced its evidence.

```json
{
  "version": 2,
  "prompt": "Resolve issue #42 from repo",
  "machine": {"id": "issue-delivery", "version": 2, "sha256": "…"},
  "entry": "triaged",
  "steps": {
    "triaged": {"agent": "dispatcher", "objective": "Confirm #42 is open and not already fixed"},
    "planned": {"agent": "agent-planning", "objective": "Plan the change against the code as it is"},
    "plan-reviewed": {"agent": "agent-plan-reviewer", "objective": "Judge the plan's feasibility"}
  },
  "edges": ["triaged->planned", "triaged->disposition", "plan-reviewed->implemented", "plan-reviewed->planned"],
  "terminal": ["closed"],
  "rationale": "The plan's verdict decides whether the change proceeds."
}
```

Validation, all refusals naming the offending state:

| # | Rule |
| --- | --- |
| R1 | `version` is exactly 2; the document decodes strictly; unknown keys refuse. A list of steps is refused as the old shape. |
| R2 | `machine` id, version and digest equal the machine actually loaded. |
| R3 | `entry` is the machine's start state; every name in `steps` is a declared state; every state reachable from `entry` declares a step. |
| R4 | Each state's agent is admitted by that state **and** has a packet in the configuration, and is **not** the special agent; each objective is non-empty. |
| R5 | `edges` acknowledges **exactly** the machine's edges among the declared states, as `<from>-><to>`: not fewer (dropping an edge disbands a gate) and not more (an invented edge is a branch the machine never declared). |
| R6 | Every named terminal is a machine terminal, and one is reachable from `entry`. |
| R7 | Run time: no state is visited more than `maxVisits` times; the bound is checked before a state is entered again. |
| R8 | The planner harness fills `prompt` from the exact `--prompt` bytes before validation and before recording `route.accepted.json`; the planner is never asked to transcribe it, and its reply remains raw in `reply.raw`/`reply.json`. An externally supplied route validated with `--prompt` is still refused on a mismatch. |
| R9 | The document is ≤ 1 MiB and declares ≤ 64 states. |

A refusal is a first-class result: the run records the raw planner reply, its
digest, the failed rule and the offending path. Nothing is "repaired" silently,
and a refused route never starts a step.

## 7a. Route worktree preparation

Top-level preparation is **harness-owned** and runs on every planning launch
before the route planner or any MCP-owning Klipspringer instance starts. It is
not a role-packet lifecycle and requires no packet manifest. Independently
optional `environment.sh`, `init.sh` and `de-init.sh` live at the worktree root.
Special agents run no role hooks; #115's ordinary role lifecycle is unchanged.

Preparation runs in this order after the run directory exists:

1. Validate top-level script containment, type, readability, syntax and mode.
2. Take the per-worktree preparation lock under a bounded wait.
3. Source `environment.sh` in the worktree and retain only its exported-name and
   digest delta.
4. Verify the route config against Git or verified provenance.
5. Run top-level `init.sh`, if present, while holding the same lock.
6. Build or refresh and verify the puku index, then record provider and
   stack-graph state.
7. Validate planner-permitted MCP paths and probe puku HTTP MCP readiness.
8. Seed or validate `events.log` and append the attempt.
9. Persist the attempt and freeze its complete record as a run input before
   constructing the planner envelope.

`TestRepeatedPreparationIsIdempotent` covers repeated preparation, including one
build and one bounded refresh, one record and event per attempt, and a reusable
lock after each attempt.

Any preparation refusal aborts before planner launch and records
`failure.json` with kind `preparation` and a P rule. Missing scripts are no-ops;
they do not skip any deterministic verification. All process execution is
bounded and process-group scoped.

The config must be a regular file contained in a Git worktree. A tracked file
must equal `HEAD`; an untracked file needs an `hc compile` provenance manifest
for which every listed output digest and every current source digest matches. **Preflight verifies only a
tracked-clean configuration or provenance. It never materializes configuration;
the harness/Eland owns materialization of `agents/hartebeest.route-noentry.json`.**

`PUKU_HOME` is preparation-owned at `<preparation-root>/puku-home` unless the
operator already exported an absolute value. The record identifies the source.
It cannot be set by a top-level or role delta. Environment composition is
harness-first and operator-last: top-level delta, ordinary role delta where
applicable, preparation-pinned `PUKU_HOME`, then operator launch and
child-environment policy. The same frozen top-level delta and pin apply to the
planner, every ordinary visit and every special-agent launch.

The index must exist at the worktree `HEAD`, with a recorded path and digest.
Provider status records ready or explicitly unavailable, and stack-graph state
records either its executable or its absence; unavailable providers are facts,
not automatically refusals. Planner-permitted MCP paths must be contained.
The puku probe binds loopback and requires HTTP 200 plus a JSON-RPC result for
`initialize` before its deadline. Preflight does not build configured MCP
servers; Klipspringer still builds those at step launch.

With storage layout, preparation state lives under
`<issue-dir>/state/preflight/<worktree-digest-prefix>/` and events under
`<issue-dir>/events.log`; legacy state uses corresponding paths beneath
`<state-root>`. The fixed event-log prefix is three comments — issue identity,
`<UTC RFC3339> <KIND> <source>: <event> | evidence=<pointer>` format, and the
append-only instruction — followed by one blank line. An existing log is never
moved or rewritten; each attempt appends one event.

`preparation.json` is atomically replaced and `preparations.jsonl` appends every
attempt; both are `0600`. Records carry run/issue/worktree/`HEAD` identity,
script and config provenance, environment names and value digests, puku home and
index identity, provider/MCP/events state, command status/timing/argv and stream
digests, de-init state, notes and failure metadata. Neither environment values
nor output text is retained. A record over 1 MiB is refused.

The full successful record is the single frozen run input named by
`planning.json.preflight.recordPath` and authenticated by `recordSha256`; the
summary also carries its byte length, worktree/`HEAD`, config and script
digests, delta digest, puku home/source, index identity, events path and start
time. The full record is under `inputs/` with storage layout and at the run root
otherwise. Execution reads that frozen input, not the mutable latest record or
attempt log, and cross-checks it against the summary before any visit. Resume
re-verifies the environment name set and frozen files without re-probing the
provider or MCP endpoint.

Top-level de-init runs once only when execution reaches a declared terminal. It
uses a fresh context and the preparation lock, tolerates incomplete init, and is
recorded in the journal, `<run>/preflight.deinit.json`, the attempt log and
`events.log`. A suspension or resume is not terminal and runs no de-init; the
marker prevents repetition, and de-init failure is recorded rather than making
terminal work fail. **Worktree retirement does not trigger Hartebeest de-init:
the harness/Eland owns retirement-time cleanup.**
`TestDeinitRunsOnceAtTerminal` covers the no-op resume boundary, fresh-context
terminal run, absent script and marker-backed second-visit skip.

### Preparation refusals

| Rule | Condition | Tests |
| --- | --- | --- |
| P1 | A top-level script is not a regular file, is a symlink, escapes the worktree, is unreadable or fails `bash -n`; or init/de-init lacks an executable bit. | `TestScriptValidationRefusals` |
| P2 | `environment.sh` exits, execs or fails before after-capture; times out or is canceled; or the run-time exported-name set differs from the frozen set. | `TestEnvironmentFailureStopsPreparation`, `TestChangedTopLevelScriptRefusesTheRun` |
| P3 | The route config is not a regular contained file; the worktree is not a Git worktree; an untracked config has no verified provenance; a tracked config differs from `HEAD`; or any listed provenance output/current-source digest mismatches. A worktree HEAD differing from frozen preparation is accepted only through the journaled declared `mayAdvanceHead` transition path; unproven drift refuses. | `TestConfigRefusals`, `TestUntrackedConfigWithoutProvenanceRefuses`, `TestMatchingConfigIsAccepted`, `TestNonAgentsProvenanceOutputMismatchRefusesP3`, `TestReconcilePreparationHeadRefreshesOnlyForJournaledTransition` |
| P4 | Puku is absent, index preparation fails or times out, or the index is absent or still at another commit after preparation. | `TestMissingPuku`, `TestStaleIndexRefreshesOnce`, `TestStillStaleIndexRefuses` |
| P5 | Declared stack-graph tooling builds no executable. | `TestStackGraphBuildRefusal` |
| P6 | The preparation lock cannot be created or acquired within its bound. | `TestLockTimeoutRefuses` |
| P7 | `events.log` is a symlink or non-regular, unreadable or unwritable, or lacks the exact three-comment header plus blank line. A header refusal names the expected and actual first line. | `TestEventsLogRefusals` |
| P8 | A planner-permitted MCP path escapes the worktree, or puku HTTP MCP does not answer `initialize` with HTTP 200 and a JSON-RPC result before its bound. | `TestMCPPathEscapeRefuses`, `TestPukuMCPTimeoutRefuses` |
| P9 | Top-level `init.sh` exits non-zero, times out or is canceled. Preparation aborts and `failure.json` records kind `preparation`, rule P9. De-init failure is recorded, not fatal. | `TestInitFailureRefuses`, `TestInitTimeoutKillsTheProcessGroup`, `TestDeinitFailureRecordedNotFatal` |
| P10 | The preparation record or `events.log` cannot be written, or the record exceeds `maxPreparationRecordBytes` (1 MiB). | `TestRecordWriteRefusal` |

## 8. Planning run

```sh
hartebeest plan \
  --config ~/private/agents.json \
  --machine /path/to/issue-delivery.json \
  --cwd /path/to/checkout \
  --state-root ~/.local/state/hartebeest \
  --storage-root ~/eland \
  --sassaby-root ~/.local/state/hartebeest/sassaby \
  --planning-issue owner/project#42 \
  --prompt "Resolve issue #42 from repo"
```

`--planning-issue` is required and canonical (`owner/repository#number`): the
planner is a live agent instance and its `@tools`/`@liveness`/`@session`/
`@supervision` rows must name the issue they serve. Use the single issue the plan
serves, or one umbrella issue when the plan covers several.

1. Load the configuration: validate the document, every packet and the catalog.
   Refuse before any process starts.
2. Freeze inputs into a new run directory: authored configuration, projection,
   catalog, machine, prompt — each with its SHA-256.
3. Compose the planning prompt: the operator prompt, the machine document, the
   catalog, the route output contract, the statement that the harness supplies
   `prompt`, and the instruction to answer with one JSON object only.
4. Write a Klipspringer v1 launch envelope (`--run-config`) whose `options.config`
   is the projection and whose `options.instructions` is the route-planner's own
   packet manifest.
5. Start `klipspringer run --run-config …`, wait for the ready file, and record the
   attested run identity, session ID and supervisor identity.
6. Obtain the planner's final assistant message (D4), then stop the session.
7. Extract exactly one JSON object, fill the `prompt` member from the exact
   operator prompt bytes, decode strictly, validate R1–R9, and either accept the
   route or record the refusal. A planner that cannot plan answers with the
   declared `{"version":1,"refusal":"..."}` object; that is recorded as
   `planner-refused`, never interpreted as a route.
8. Print the accepted route as a compact step list; write `route.accepted.json` and
   the planning evidence into the run directory.

With `--storage-root`, the run directory is
`<root>/<leaf-project>/<issue>/logs/<run-id>`, the frozen inputs are written
beneath its `inputs/` directory, and the accepted plan is mirrored into
`<root>/<leaf-project>/<issue>/plans/<run-id>`. Canonical configuration stays in
the repository/worktree; the snapshot is evidence, not a second configuration
root. Without the flag the legacy `<state-root>/runs/<run-id>` layout is kept.

## 9. D4 — how the planner's answer is obtained (open)

Klipspringer documents three usable surfaces.

| Option | Mechanism | Strength | Weakness |
| --- | --- | --- | --- |
| **A** *(recommended)* | Use the authenticated URL and session ID from the ready file, read the final assistant message from the OpenCode V2 API | documented integration path; no new Klipspringer contract | Hartebeest must implement message selection (last assistant turn, exclude tool calls) and a bounded wait |
| **B** | Reuse Klipspringer's `coordinator` engine, which already returns one validated structured result | engine-owned structure and refusal | review-shaped contract; heavier than a route needs |
| **C** | Have the planner write `route.json` into the working directory, then read it | simplest | the agent writes into the target checkout, and a missing file is indistinguishable from a failed turn |

Whichever wins, the raw reply is persisted and the route is treated as untrusted
input: strict decode, bounded size, never interpolated into a shell command.

## 10. Execution

**Implemented (M4/M5, graph routing in v0.5).** The evidence contract: a step's
agent answers with exactly one JSON object naming each `exit` name and an existing
artifact; `run`/`resume` require the operator's explicit `--accept evidence`; the
journal is append-only and hash-chained.

`hartebeest run --route <run>/route.accepted.json` walks the route:

- One Klipspringer instance per **visit**, with the state's agent as the role and
  that agent's own packet as `--instructions` — never the catalog, never a
  sibling's packet. A re-entered state is a new visit (`planned-2`) with its own
  instance directory; the visit before it is never overwritten.
- The state is complete only when its `exit` evidence is present and every artifact
  exists and hashes. Missing evidence stops the route at that state; it never
  advances on a partial result.
- **Routing is decided after the evidence, not before it.** Exactly one edge whose
  guards hold is taken. No satisfied edge stops the route and reports every guard
  it considered; two satisfied edges stop it as an ambiguity defect. There is no
  fallback edge.
- **Guards select, preconditions veto.** After a guard fires, the target state's
  `requires` probes run. A shut precondition stops the route and names the agent's
  own condition; the router never re-routes around it.
- **The plan-check artifact is the gate's only authority.** Where an edge declares
  `plan-check`, prompt rendering reports DEFERRED without running the checker.
  At entry the gate runs `utility-scripts/plan-check.sh --result` once against the
  final `plan.accepted` and atomically installs the immutable per-visit result at
  `steps/<step>/plan-check.result.json`. A pass requires valid
  `plan-check.result.v1`, `status: "pass"`, no findings, `truncated: false`, and
  matching plan, narrative, checker and worktree-head hashes. Missing, malformed,
  stale, unchecked, error and contradictory results fail closed. Only a truly
  absent checker path is a no-op: a present non-regular or dangling path is a
  `malformed` refusal, and a present regular checker that writes no result is an
  `unsupported` compatibility refusal. Both gate-side refusals install a bounded
  immutable refusal artifact that is never overwritten. Stdout, `plan-check.log`
  and `events.log` are advisory and never a fallback authority.
- The completed or stopped journal row's additive `planCheck` object records only
  the result `artifact`, `sha256`, finding count and `status`, including for
  gate-side refusals; full findings live only in the artifact. Older binaries
  strictly reject this unknown journal field,
  while older journals omit it and remain readable. Replay never reruns a completed
  visit's gate, a resumed stopped visit receives a fresh directory and result, and
  an existing result in the same visit is validated but never overwritten.
- Every visit and every routing decision is journaled, with the guard that fired,
  so the walk can be read back: `triaged -> planned (issue.selected.selected equals true)`.
- After each completed or stopped visit the local journal commit is followed by
  one append-only `@state` row on the issue leaf. The row names the transition
  (`from`/`to`), the decision and its evidence, and sets `terminal: true` on the
  row that ends the route; a stopped visit writes `from == to` with
  `outcome: "stopped"`. A Sassaby append that fails is logged and skipped, and
  `status`/`resume` reconcile missing rows from the journal, which stays
  authoritative.
- `resume` **replays** the journal: each completed entry re-selects its edge from
  its own recorded evidence, which puts the walk back where it stopped. A stopped
  visit is retried with a fresh instance.
- The last state before a terminal one is the archive. `archivist` reads that
  journal and writes the route record: what went well, what did not, each with the
  artifact that shows it, and a gap recorded as a gap. It cites; it never grades and
  it never recommends.
- Improvement runs outside the route. `advisor` reads a set of archives on a
  cadence, ranks recommendations by archive evidence, names the owning document and
  the measurement that would show the change worked, and files them where their owner
  will see it. It applies nothing; an ARFC-scale change goes to `designer`.
- Concurrency and fan-out are out of scope until a route needs them.

### Role lifecycle

After step/lease validation, an ordinary role's `environment.sh` is sourced by a
controlled Bash wrapper in the worktree and its exported before/after `env -0`
delta is computed; `init.sh` then runs immediately before Klipspringer launch.
After the agent and MCP-owning instance stop, `de-init.sh` runs before evidence
finalization. Planning and every special agent bypass all three. Absent files
are no-ops.

The delta becomes launch `NAME=VALUE` overrides plus inherited-name removal,
envelope `NAME=replace:VALUE`/`NAME=unset` entries, and the complete init/de-init
environment. Hartebeest's own process environment is never mutated. Reserved
harness prefixes and operator-declared names are dropped and recorded as
refused; harness credentials and operator policy win. Klipspringer applies the
envelope child-environment to its MCP and agent children.

A source failure or an absent after-capture caused by `exit`, `exec` or a
failing command under `set -e` stops before init and launch. Init failure,
timeout or cancellation also stops launch. A declared de-init runs whether or
not init is present, including after failed/cancelled init and all agent
outcomes; source failure alone starts neither init nor de-init. De-init failure
is recorded without failing otherwise successful work.
Each hook runs in its own process group with environment/de-init at two minutes,
init at ten minutes, SIGTERM then a grace period and SIGKILL. De-init has a fresh
context after cancellation and must tolerate incomplete init. Scripts sharing
state such as a puku index must be idempotent and use a lock such as `flock`.

Journal outcomes `lifecycle.environment`, `lifecycle.init` and
`lifecycle.deinit` record exit status, flags, duration, script SHA-256 and output
SHA-256/length for both streams. They never retain output text: a delta-based
redaction set cannot enumerate a secret in Hartebeest's inherited base, and a
failed source cannot produce the delta a redactor would need. Environment
captures live only in a per-visit scratch directory that is cleared before use
and removed after comparison.

## 11. Trust boundaries

- **Public repository.** No credentials, private instruction snapshots or execution
  records are committed. `examples/` uses generic names and synthetic values.
- **Configuration is read once.** The accepted bytes are written to the run
  directory and reused; a changed file mid-run cannot alter a launch.
- **Credentials are environment names.** Hartebeest records `api_key_env` names,
  never values, and redacts known secret values from anything it persists.
- **Lifecycle output is non-textual.** Script streams and environment values are
  represented only by names, digests and lengths; no capture file survives the
  environment comparison and Hartebeest's own environment is never modified.
- **Preparation is a launch-path boundary, not role authority.** Top-level
  scripts run before planning under the harness lock; special agents run no role
  hooks and ordinary #115 role hooks retain their own lifecycle. Harness/Eland,
  not an agent or retirement hook, owns worktree-retirement cleanup.
- **Preparation records are frozen and non-textual.** The planning receipt holds
  a bounded summary and authenticates one complete run-input record. Execution
  reads that record, never a mutable latest attempt, and retains no environment
  values or process output text.
- **Configuration origin is proved, not manufactured.** Preflight accepts a
  tracked-clean config or verified provenance and refuses everything else. The
  harness/Eland owns materialization of `agents/hartebeest.route-noentry.json`;
  preflight never writes it.
- **Puku resolution is deterministic.** `PUKU_HOME` is pinned by preparation
  unless supplied by the operator, and operator launch policy remains last.
- **Instructions are bounded to one role per agent.** Enforced by exact coverage,
  role binding and containment (§4), not by convention.
- **Planner output is untrusted.** Strict JSON, bounded size, validated against the
  machine; it is data, never an instruction to Hartebeest and never shell text.
- **Paths are contained.** The state root must lie outside the target checkout
  (Klipspringer's own rule); Hartebeest refuses a configuration, packet or catalog
  it cannot read as a regular file.
- **Fail closed.** Every refusal in this document stops the run and is recorded.
  There is no "continue anyway" flag.

## 12. Packages

```text
cmd/hartebeest        validate, catalog build, machine/route validate, materialize, plan, run, resume, status (implemented)
internal/config       configuration document and refusals (implemented, tested)
internal/packet       one role definition: manifest, role binding, containment (implemented, tested)
internal/lifecycle    validated scripts, environment delta, bounded process-group execution (implemented, tested)
internal/preflight    top-level worktree preparation, P1–P10, frozen summary and attempt record
internal/catalog      derived capability view for special agents (implemented, tested)
materialize           public: one self-contained instruction root per launch (implemented, tested)
internal/machine      state machine document, validation, digest (implemented, tested)
internal/route        the route graph, validation against machine + configuration (implemented, tested)
internal/router       guard evaluation, edge selection, entry preconditions (implemented, tested)
internal/planner      launch envelope, Klipspringer handshake, reply capture, extraction (implemented, tested)
internal/klipspringer the Klipspringer CLI contract (argv and ready-file parsing) only (implemented, tested)
internal/run          run directory, digests, refusal records (implemented)
internal/reply        the OpenCode V2 message reader and one-object extraction (implemented, tested)
internal/execution    the step loop, evidence contract, hash-chained journal, resume (implemented, tested)
```

Klipspringer is consumed as a **program**, not as an imported library: its `internal/`
packages are not importable, its published contract is the CLI plus the ready file,
and a versioned CLI boundary keeps Hartebeest usable against a released binary.

## 12a. Materialized instruction roots (settled)

Self-containment belongs to the artifact the agent consumes, not to the repository.
The repository keeps every document once, arranged for humans; `hartebeest
materialize` builds one root per launch.

```
hartebeest materialize --role analyst \
  --packet <repo>/agents/analyst \
  --pool   <repo>/docs/instructions \
  --root   <run>/root
```

Resolution starts at the role's markdown, follows every link, keeps links that stay
inside the packet, and pulls pool documents in at **their own repo-relative paths**.
Because the geometry is preserved, relative links resolve inside the root unchanged —
no rewriting, no mirror prefix, no symlinks, no duplication in source. Verification is
the guarantee: every instruction link in every materialized file must resolve inside
the root, and an instruction link that escapes is a refusal. An instruction is a
Markdown document; a link to a script or any other file is a citation the role invokes
or quotes at run time, is not pulled in by that link, and may point anywhere in the
repository. Independently of links, the three named root-level lifecycle scripts
are copied when present, at `0755`, with their manifest digests. A
link the role's dependency inventory classifies as informational is not an instruction
either. The root carries a `manifest.json` recording each file's source path and
SHA-256.

The builder is the **public** `materialize` package, so a consumer — the role-source
repository's own guard — proves this rule instead of restating it.

Klipspringer needs no change: Hartebeest points `--instructions` at
`<root>/manifest.json`, and a sandbox binds the root as its single ancestor, so the
agent can reach everything it needs and nothing else.

## 13. Milestones

| # | Outcome | Evidence |
| --- | --- | --- |
| M0 | Scaffold, license, configuration, packets, catalog | `make check` green; each refusal has a test naming its defect (42 tests) |
| M1 | Machine and route documents with R1–R9, no inference involved | **done**: `internal/machine` and `internal/route`, table-driven tests over every refusal arm, `make machine-check` |
| M2 | Planner launch: envelope, handshake, reply capture against a loopback fixture | **done**: `internal/klipspringer` + `internal/planner`; the loopback fixture test drives a real envelope and ready file, and a malformed reply is recorded |
| M3 | Route acceptance and run-directory evidence | **done**: `internal/run` freezes every input with its digest; `route.accepted.json` or `refusal.json` (kind, rule, step, reply digest) is persisted, and a refused route never starts a step |
| M4 | Execution loop with one instance per step and gates | **done**: `internal/execution` walks the accepted route, one envelope per step; a fixture route completes end to end, and a missing evidence name stops at its step with a journaled stop |
| M5 | Operator surfaces: `plan`, `run`, `status`, `resume` | **done**: each command documents its flags in `hartebeest help`; `run` and `resume` require the operator's `--accept evidence` declaration, and `status` reads the journal |
| M6 | **The route is a graph** (v0.5): guarded edges, run-time routing, entry preconditions | **done**: `internal/router` selects exactly one edge from the evidence and is fail-closed on none or many; a rejected plan routes back to planning (the live plan-routing defect); preconditions veto without rerouting; resume replays the journal to the same frontier; every routing decision is journaled with the guard that fired |
| M7 | Route worktree preparation before planning | `internal/preflight` owns P1–P10, deterministic config/index/provider/MCP/event verification and non-textual records; `planning.json` carries the summary and `inputs.json` authenticates the frozen record; terminal-only de-init and harness-owned retirement/materialization boundaries stay outside role hooks |

## 14. Open decisions

| # | Question | Status |
| --- | --- | --- |
| D1 | Add the node to Blesbok, project it away, or split the file? | **settled: project** |
| D2 | Inline instructions, reference the directory, or another file? | **settled: reference packets (per agent) and a derived catalog (special agents)** |
| D3 | Is `route-planner` required, and are unknown special agents refused? | settled: required; unknown refused |
| D4 | How is the planner's structured answer obtained? | **settled: A** — the authenticated OpenCode V2 message endpoint from the ready file, with strict extraction |
| D5 | Does the first revision execute, or stop after planning? | **settled: stop after planning; `run` requires the operator's explicit `--accept evidence`** |
| D6 | Klipspringer as a program or as an imported module? | recommended: program |
| D7 | Who chooses the agent per step — planner or machine? | recommended: machine admits, planner selects within that set |
| D8 | Evidence store: plain run directory or Sassaby projection? | **settled: plain run directory first** — a hash-chained `journal.jsonl` beside the frozen inputs |
| D9 | Are fix cycles allowed? | recommended: yes, bounded by `maxVisits` |
| D10 | May the planner ask the operator questions mid-planning? | recommended: no in the first revision |
| D11 | Is the catalog a committed artifact or derived per run? | recommended: committed for review, re-derived into the run directory at plan time and both digests recorded |
| D12 | Who regenerates the catalog after a role change? | recommended: `validate` refuses a stale catalog and names the fix; CI runs the same check |
| D13 | How many roles, and is the set closed? | **the client's business**: Hartebeest carries no role set; a client declares its own |
| D14 | Is the role contract required or optional in a packet? | **settled: required** — a packet declares the triple or none of it, and the target state declares all three for every agent |
| D15 | Is deployment human-gated? | **settled: development is deployed by agents and is required; production stays human-gated** |
| D16 | Where does continuous improvement run? | **settled: `archivist` is a machine state that closes every route; `advisor` runs outside a route on a cadence over many archives** |
| D17 | May the advisor apply its own recommendations? | **settled: never** — a recommendation names its owner; an ARFC-scale change goes through `designer` |
| D18 | Is `special-agents` "the planner" or "roles that read the whole catalog"? | **open — recommended: the latter.** The advisor must read every contract to recommend changing one, so the node generalizes to catalog readers and the planner-only rule (R4) becomes "a catalog-reading role never executes a step" |

## 15. Non-goals

- A model router (Blesbok), a session recorder (Klipspringer), or a scheduler.
- Repository-specific policy: no skill path, role name or workflow is embedded in
  Hartebeest; those arrive through the configuration, the packets and the catalog.
- Autonomous merging or deployment: a route may name such a step, but executing it
  remains the operator's decision.
