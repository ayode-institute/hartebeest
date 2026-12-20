<!--
© 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
SPDX-License-Identifier: MIT

Licensed under the MIT License. See LICENSE in the repository root.
https://ayode.institute
-->

# Hartebeest

Hartebeest plans a route through a declared state machine, then hands each step
to the agent that should do it. It is a Linux orchestrator written in Go that
builds on [Klipspringer](https://github.com/ayode-institute/klipspringer):
Klipspringer owns one agent session and its evidence, Hartebeest owns the plan
that decides which sessions happen, in what order, and on what evidence.

![A Swayne's hartebeest in tall grass at Senkelle, Ethiopia](https://upload.wikimedia.org/wikipedia/commons/thumb/a/a3/Swayne%27s_hartebeest_%28Alcelaphus_buselaphus_swaynei%29.jpg/960px-Swayne%27s_hartebeest_%28Alcelaphus_buselaphus_swaynei%29.jpg)

*A Swayne's hartebeest (Alcelaphus buselaphus swaynei) at Senkelle Swayne's Hartebeest Sanctuary, Ethiopia; the hartebeest is a savanna antelope found across sub-Saharan Africa. Photograph: Charles J. Sharp, CC BY-SA 4.0, via [Wikimedia Commons](https://commons.wikimedia.org/wiki/File:Swayne%27s_hartebeest_%28Alcelaphus_buselaphus_swaynei%29.jpg).*

The input is one operator prompt — for example `Resolve issue #42 from repo` —
and one configuration document. Hartebeest starts the configuration's
**route-planner** agent through Klipspringer. That agent reads the prompt and the
state machine, and returns a **route**: an ordered walk through the machine that
names, for each state, the agent that will act and the evidence that lets the
route leave it. Hartebeest validates the route against the machine and the
configuration before anything else runs. A route that names an unknown state, an
illegal transition, an undefined agent, or no terminal state is refused.

Hartebeest never edits a target repository and never selects a model. Klipspringer
owns execution and evidence; [Blesbok](https://github.com/ayode-institute/blesbok)
owns provider routing. This project is public MIT software; private configuration,
provider credentials and instruction repositories belong outside it.

**Status.** The configuration document, the instruction packets it references,
the capability catalog derived from a role tree, the declared state machine and
route validation (R1–R9) are implemented and tested. `hartebeest plan` freezes
the inputs, launches the configuration's planner through Klipspringer, and
records either the accepted route or a refusal with its rule and step.
`hartebeest run` then executes the accepted route one instance per step, and
`status` reads the run's journal. Everything in
[docs/design.md](docs/design.md) M0–M5 is implemented and tested.

## Contents

- [Build and validate](#build-and-validate)
- [Planning](#planning)
- [Execution](#execution)
- [Storage](#storage)
- [The state machine](#the-state-machine)
- [Install](#install)
- [Configuration](#configuration)
- [Status and versioning](#status-and-versioning)
- [License](#license)

## Build and validate

```sh
make build
bin/hartebeest catalog build --agents /path/to/agents --output /path/to/catalog.json
bin/hartebeest validate --config examples/agents.json
bin/hartebeest materialize --role <agent> --packet <repo>/agents/<agent> \
  --pool <repo>/docs/instructions --root <run>/root
bin/hartebeest machine validate --machine examples/machine.json
bin/hartebeest route validate --machine examples/machine.json --route <route.json> \
  [--config examples/agents.json] [--prompt "<operator prompt>"]
bin/hartebeest plan --config examples/agents.json --machine examples/machine.json \
  --cwd /path/to/checkout --state-root ~/.local/state/hartebeest \
  --storage-root ~/eland \
  --sassaby-root /path/to/mount --planning-issue owner/project#42 \
  [--tracker-locator group/project!42] \
  --prompt "Resolve issue #42 from repo"
bin/hartebeest run --route <run>/route.accepted.json --accept evidence --storage-root ~/eland
bin/hartebeest status --run <run> --storage-root ~/eland
bin/hartebeest resume --run <run> --accept evidence --storage-root ~/eland
```

## Planning

`hartebeest plan` writes one run directory under `<state-root>/runs/`:

| Artifact | Content |
|---|---|
| `agents.authored.json` | the exact configuration document that was validated |
| `agents.projection.json` | the Blesbok-safe projection handed to Klipspringer (D1) |
| `catalog.json`, `machine.json`, `prompt.txt`, `planner.packet.json` | the frozen planning inputs, each with a SHA-256 in `inputs.json` |
| `planning.prompt` | the exact prompt the planner was given |
| `launch.json` | the Klipspringer run-configuration envelope |
| `ready.json`, `reply.raw`, `reply.json` | the attested session identity and the planner's raw and extracted answer |
| `route.accepted.json` | the accepted route, with the frozen per-issue announcement when the repository enables board automation |
| `refusal.json` | the refusal kind, rule, offending step, bound reply digest and reason |

A refusal is a first-class result: it exits non-zero, never starts a step, and
never rewrites the answer.

With `--storage-root` (absolute; the fleet uses `~/eland`), the run's raw
directory is
`<storage-root>/<leaf-project>/<issue>/logs/<run-id>/`, and the frozen inputs
are filed beneath its `inputs/` directory. The accepted route (or refusal) is
mirrored into
`<storage-root>/<leaf-project>/<issue>/plans/<run-id>/`, and the run never
creates a global configuration directory: `agents.json`, `agents/hartebeest.json`
and `state-machine.json` stay in the repository or worktree they came from, and
only the exact bytes a run used are frozen as evidence.

The planning issue is **required** and **canonical** (`owner/repository#number`):
the owner is the one part of the issue the leaf cannot encode, and every
`@tools`, `@liveness`, `@session` and `@supervision` row must name it. Planning
has no issue address of its own, so `--planning-issue` names the single issue the
plan serves or the umbrella that covers its issues. Its leaf receives the
planner's rows; a planning launch without one is refused.

### Per-issue announcement

When `<cwd>/.agents/board/transition-map.json` exists with `enabled: true`, the
plan freezes an `announcement` into `planning.json` and
`route.accepted.json`:

```json
"announcement": {
  "provider": "github",
  "locator": "ayode-institute/oribi#14",
  "program": ".agents/board/enqueue-transition.sh",
  "programSha256": "…",
  "timeoutSeconds": 30
}
```

The provider and locator are opaque to Hartebeest; a GitLab or Jira locator is
just a different string. `--tracker-locator` names the non-GitHub locator; for
GitHub it defaults to `--planning-issue`. `run` verifies the hook digest and
uses the frozen announcement for every transition and stop. A route with no
announcement runs no hook. `HARTEBEEST_HOOK_PROGRAM` is retired and is never
read; `--hook-program` is an explicit legacy override for a route with no
announcement and is never consulted for a route that carries one.

## Execution

`hartebeest run --route <run>/route.accepted.json --accept evidence` walks the
accepted route one step at a time. Each step gets its own Klipspringer instance
and that agent's own packet — never the catalog, never a sibling's packet — and
must answer with one evidence object naming the artifacts that satisfy the
state's `exit` list. Every artifact must exist, inside the target checkout or
the run directory, and is recorded by SHA-256.

- A missing or invented evidence name stops the route at that step; the journal
  records the stop and the reason.
- `journal.jsonl` is append-only and hash-chained: from-state, to-state, step,
  agent, evidence digests and the instance run directory.
- `resume` re-enters the same route and skips only the steps the journal records
  as completed; it never repeats a completed step.
- A step is abandoned only after an inactivity window with no new completed agent
  turn (`--idle-timeout`, default 20m; tool-call turns are progress). An optional
  `--max-duration` total cap defaults to none.
- The configuration, machine and projection are re-verified against the digests
  frozen at planning time; a changed input refuses the run.
- Every completed or stopped route step appends one `@state` row to the issue
  leaf after the local journal commit. `journal.jsonl` stays authoritative; the
  row's `from`/`to` name the transition, a terminal row sets `terminal: true`,
  and a stopped visit writes `from == to` with `outcome: "stopped"`. A Sassaby
  append that fails is logged and skipped, and `status`/`resume` reconcile the
  missing rows from the journal.
- Per-step evidence and the final verdict are mirrored into
  `evidence/<run-id>/`; the raw instance directories stay under
  `logs/<run-id>/steps/`.

## Storage

Storage v2 puts one issue's whole record under its leaf project and number:

```
~/eland/
├── registry/                       # Sassaby mount
├── sassaby/store/                  # Sassaby backing store
├── logs/                           # supervisor-level logs
└── <leaf-project>/<issue>/
    ├── logs/<run-id>/              # raw journal, payloads, telemetry, console
    │   ├── inputs/                 # the exact configuration and route snapshots
    │   └── steps/<step-id>/        # one raw instance directory per visit
    ├── plans/<run-id>/             # accepted route, planning record, reply
    ├── evidence/<run-id>/          # verdict and per-step evidence copies
    └── state/                      # ready/launch/config, liveness.json,
                                    # supervision.json, lease.json,
                                    # workflow.json, opencode.db
```

`<leaf-project>` is the registry address's project (dots become hyphens, for
example `codermerlin-academy-backend`), and `<issue>` is the decimal issue
number. Hartebeest derives the layout from the canonical issue; it does not
accept a global configuration directory.

Klipspringer receives the issue `state` directory and the run's `telemetry`
directory explicitly, and its existing `--state-root` is set to the per-step raw
directory under `logs/<run-id>/steps/`. When `--storage-root` is absent the
legacy `<state-root>/runs/<run-id>` layout is kept, so old runs still resume.

### `@state`

The issue leaf carries one append-only collection Hartebeest owns:

| Field | Meaning |
|---|---|
| `v`, `seq`, `ts` | row version, monotonic sequence in the leaf, and instant |
| `issue`, `run`, `host` | canonical issue, Hartebeest run, and host |
| `step`, `agent`, `instance`, `agentRun` | the visit and the Klipspringer instance that served it |
| `from`, `to` | the route states the transition left and reached |
| `outcome` | `completed`, `stopped`, `abandoned`, or `failed` |
| `decision`, `reason`, `durationMs` | the evidence value that selected the edge, why, and how long the visit took |
| `evidence` | artifact paths the step produced |
| `terminal` | true on the row that ends the route |

A completed visit names the edge it selected; a terminal completion names the
terminal as both `from` and `to` and sets `terminal: true`. A stopped visit
writes `from == to`, `outcome: "stopped"`, with the reason the harness recorded.
The last row is the current route state/result; there is no separate `@result`.

Rows are appended to `<leaf>/@state[_count]` on a Sassaby mount (and to
`<leaf>/@state` otherwise) only after the local journal commit. `seq` is the
next integer in the leaf and a row is deduplicated by run, step and outcome, so
a replay cannot duplicate a transition. If the registry append fails, Hartebeest
logs it and continues; `status` and `resume` read the authoritative
`journal.jsonl` and append any missing rows.

### `state/lease.json`

A live route also publishes a local lease snapshot beside `liveness.json` and
`supervision.json`. It is replaced atomically. The intermediate wait is not a
route transition, so it stays out of the journal; the final release is recorded
there with its outcome.

| Field | Meaning |
|---|---|
| `v`, `ts`, `issue`, `run`, `step`, `instance` | row version, writing instant, and the route and visit the row describes |
| `state` | `none`, `lease-pending`, or `held` |
| `leaseId`, `keys`, `acquiredAt`, `expiresAt` | present when `held`; `expiresAt` moves with each renewal |
| `pending` | present when `lease-pending`: requested `keys`, `blockers` (resource, lease id, holder identity, expiry, fence), `attempt`, `since` and `deadline` |

The writer records `none` from the first step onward, so a reader can
distinguish "no lease held" from a missing record ("not recorded"). A route
waiting for a held resource stays live and retries with bounded backoff; it
records `lease-pending` rather than stopping, and the leaf is not marked
suspended. The retry interval and pending deadline are launch parameters
(`--lease-retry-interval`, `--lease-pending-timeout`). A deadline expiry or
cancellation is a clean stop whose reason names the blocking key and holder. A
write failure is logged and never fails the route; the reader then reports
"not recorded" rather than a guessed value.

A lease span is a **region of the walk**, not a pair of one-shot flags. A
`fromNode`..`throughNode` span opens on entry to `fromNode`, stays open while the
current state can still reach `throughNode`, and closes on the first transition
to a state that cannot reach it. A loop that returns to `fromNode` therefore
keeps the same lease across every pass; `onExhausted` needs no special case,
because it is just a state that either can or cannot reach the span end.

An `atNode` span is active only at that exact state. The next transition closes
it, even when the route can loop back later, because the state that needed the
resource is no longer running. A later re-entry opens a new epoch. A future span
is not acquired merely because the walk can still reach it: when the walk enters
the span, the holder expands the lease it already holds or acquires a new one.

A definitive exit ends that span epoch. A later entry to `fromNode` starts a new
epoch: if the run still holds a lease for other spans, the holder atomically
expands it for the new span's keys (Kudu `Expand`); if it holds none, it acquires
a new lease. A resumed process reconstructs the open and closed spans from the
journal's completed and routed rows before it acquires anything, so a resume
inside a span does not run unprotected and a resume after the exit does not
re-hold a finished span.

SIGINT and SIGTERM are stops, not aborts. Execution returns through its cleanup
path, the deferred release returns the lease, and the journal records a
`lease-release` row with the lease id and keys (or the release error). SIGKILL
cannot run that path; the lease then survives until its TTL, and Eland reports
the stop as a bypassed release.

### `state/workflow.json`

The writer also publishes the canonical workflow state beside the lease
snapshot. This is separate from the route machine and from the liveness verdict:

| State | Meaning |
|---|---|
| `queued` | admitted by Eland, not started |
| `active` | executing, including fixing a failed gate |
| `waiting-for-lease` | waiting on a named Kudu lease held elsewhere |
| `waiting-for-dependency` | parked until another issue or route reaches a declared terminal state |
| `needs-human` | parked for an authorized decision |
| `failed` | the runner/environment could not proceed; resumable after repair |
| `completed` | positive terminal |
| `abandoned` | negative terminal with an authorized decision |

Attributes such as `gate`, `gateResult`, `lastError`, `retryCount`,
`pendingLease`, `heldBy`, `expiresAt`, `dependsOn`, `wakeWhen`, `parkedAt`,
`question`, `finding`, `abandonedBy`, `abandonReason` and `decidedAt` travel
with the state; they are never states themselves. A gate failure is
`gateResult=failed` on `active` or `needs-human`, never `gate-failed`.

A lease denial records `waiting-for-lease` with the pending keys, holder, expiry
and retry count. A deadline expiry records `failed` with `lastError`; a
decision-required stop records `needs-human` with a question. A launch declared
with `--depends-on REF` checks that dependency's workflow record before the
first visit: it proceeds when the dependency has reached `--wake-when`
(`completed` by default), records `needs-human` when the dependency was
abandoned or completed short of the declared wake state, records `failed` when
the dependency failed, and otherwise records `waiting-for-dependency` with
`dependsOn`, `wakeWhen` and `parkedAt` and parks the run. The wait is journaled
as `dependency-wait`, which replay ignores: it is not a visit and spends none of
the entry state's budget. A dependency with no recorded workflow state is
unrecorded, never assumed.

The negative terminal is written as `abandoned` only when `--abandoned-by` and
`--abandon-reason` name an authorized `human:` or `policy:` actor and carry a
`decidedAt`; otherwise the writer records `needs-human` and asks for the
decision. Readers accept the legacy `lease-pending` and queue tokens for one
release, but writers emit only the canonical values.

## The state machine

A **machine** is the documented edge set: each state names the agents admitted to
it, the states it may move to, and the evidence a step there must produce. A state
with no exit evidence is refused (an ungated transition), one that cannot reach a
terminal state is refused (a dead end), and one nothing reaches from `start` is
refused (decoration). `maxVisits` bounds a loop, so a fix cycle is expressible
without permitting an unbounded route.

A **route** is one walk through that machine, produced by the configuration's
special agent — the route planner. It is untrusted: strict decode, bounded size,
validated against the machine and the configuration, and refused with the rule and
the offending step. The planner names the agents of each step and never takes one
itself.

`examples/` is illustrative and self-contained: three example roles, their
packets, the catalog derived from them, and a configuration that references all
three. Provider names, models and credentials are deployment choices; never
commit production values here.

```
valid examples/agents.json
agents 3 implementer orchestrator router
route-planner orchestrator
packets 3
catalog /…/examples/catalog.json 3 agents
```

## Install

```sh
./install.sh --dry-run
./install.sh
export PATH="$HOME/.local/bin:$PATH"
```

`install.sh` requires Linux, Git and the Go version named in `go.mod`; it runs
the repository tests and vet, builds the CLI with the Git tag stamped into
`hartebeest version`, and installs the binary and the MIT license under
`~/.local`. `./install.sh --check` verifies the prerequisites, and
`KLIP_INSTALL_ROOT` changes the prefix. Installation starts no agent session,
makes no model request and publishes nothing. `make test-install` exercises the
installer against a disposable prefix and an isolated `PATH`.

## Configuration

A Hartebeest configuration is a Klipspringer `agents.json` document — `providers`
and `agents`, unchanged — with three Hartebeest-owned nodes declared beside them.

```json
{
  "special-agents": {
    "route-planner": {"agent": "orchestrator"}
  },
  "instructions": {
    "router":           {"packet": "roles/router"},
    "orchestrator":            {"packet": "roles/orchestrator"},
    "implementer": {"packet": "roles/implementer"}
  },
  "capabilities": {
    "catalog": "catalog.json"
  }
}
```

### Who reads what

| Node | Consumer | Reads |
| --- | --- | --- |
| `special-agents` | the special agent (`route-planner`) | **the entire catalog** — every role's definition, skills and operations, because planning a route means choosing among all of them |
| `instructions` | each ordinary agent | **one** role definition: its own packet, and nothing else |

Nothing is inlined. A *packet* is a directory holding a `manifest.json` in
Blesbok's version-1 instruction schema plus the files it names — the unit a
Klipspringer launch consumes. A *catalog* is derived from a role tree by
`hartebeest catalog build`: one entry per agent with its mission, its four role
documents, its skill names, and the operations it owns or may call.

### Role contract

Every role declares one mission line in `role.md` and three documents beside it:
`preconditions.md` (may the agent begin?), `postconditions.md` (when is its work
complete?) and `invariants.md` (what may it tolerate while working?). The mission is
derived from `role.md`; the three documents travel inside the packet, so the planner
and the launcher read the same bytes.

Which roles exist is the client's declaration, not this project's: Hartebeest
validates the *shape* of a contract and refuses a partial one, and carries no
catalogue of anyone's roles. The `examples/` roles — `router`, `implementer`,
`route-planner` — are illustrative, never a real agent's name.

### Refusals

| Condition | Result |
| --- | --- |
| `special-agents.route-planner.agent` names a key not in `agents` | refused, naming the value and the defined agents |
| an `instructions` entry names an agent not in `agents` | refused, naming the orphan |
| an agent in `agents` has no packet | refused: every agent needs exactly one role definition |
| a packet declares a `role` other than the key it is filed under | refused — Klipspringer takes the role **from the manifest**, so a mis-filed packet would otherwise launch the wrong agent silently |
| a packet file resolves outside its own directory | refused: one agent, one role definition |
| a packet file's bytes do not match its declared `sha256` | refused |
| a packet declares no `role.md` | refused: the role binding must be provable |
| the catalog is missing an agent, or carries one the configuration does not define | refused |
| the catalog was built from a different `role.md` than the packet carries | refused, with the remedy (`rebuild the catalog`) |
| a packet declares only part of the role contract | refused — all three files or none |
| the catalog was built from different contract documents than the packet carries | refused, naming the document and the remedy |
| a role declares no mission line, or more than one | refused at `catalog build` |
| unknown top-level node, unknown special agent, unknown field, trailing JSON | refused |

The document is read strictly and its accepted bytes are retained, so a launch
consumes the same document that was validated. References are resolved relative
to the configuration file.

## Status and versioning

`v0.x`, pre-release: planning, execution, resume and status are implemented and
tested against the design in [docs/design.md](docs/design.md). No compatibility
promise is published yet; a breaking change may land in a minor release, and its
commit message says so. The importable package is
[`materialize`](https://pkg.go.dev/github.com/ayode-institute/hartebeest/materialize);
everything else outside `cmd/` is under `internal/` and private.

Report problems against the current `main`. [SECURITY.md](SECURITY.md) states what
is supported and how to report a vulnerability privately; [CONTRIBUTING.md](CONTRIBUTING.md)
describes the development checks and the [Code of Conduct](CODE_OF_CONDUCT.md)
governs participation.

## License

MIT. See [LICENSE](LICENSE). Source-file headers carry the ĀYŌDÈ notice and
`SPDX-License-Identifier: MIT`.

### Files

| File | Purpose |
|---|---|
| `agents.json` | the client's provider, model and agent declaration this project shares with Blesbok |
| `agents/hartebeest.json` | the authored configuration: `providers`, `agents` and the three Hartebeest nodes |
| `agents/state-machine.json` | states, edges and the guard/visit policy |
| `agents/catalog.json` | the derived capability catalog (`hartebeest catalog build`) |
| `agents/<role>/manifest.json` | one instruction packet per declared agent |
| `~/.config/eland/runtime.json` | the operator's local runtime policy (`tmpRoot`, `childEnvironment`); optional and never committed |
| `~/.config/hartebeest.json` | the operator's local Hartebeest values; optional. `registryDirectory` may reference Eland's: `{"registryDirectory": "${~/.config/eland/registry.json:registryDirectory}"}` |
| `<run>/route.accepted.json`, `<run>/planning.json` | the accepted route and the planning receipt, per run |

The local runtime policy is read by `plan`, `run` and `resume`; `HARTEBEEST_RUNTIME_CONFIG` names an alternate file. It is compiled into every Klipspringer launch as `tmpdir-root` and `child-environment`.

A `${file:key}` reference is resolved when the local file loads. Only files
under the operator's configuration directories (`~/.config`,
`$XDG_CONFIG_HOME`) are readable, the selected value must be a string, and a
missing file or key is refused by name. `plan` uses `registryDirectory` for
both `--sassaby-root` and `--registry-root` when those flags are omitted.

## About ĀYŌDÈ

ĀYŌDÈ is a public benefit corporation dedicated to advancing youth through
opportunities in digital education. As part of that public mission, we develop our
internal tooling in the open and release it under the [MIT License](LICENSE), so
that what we build for our own programs can be inspected, reused and improved by
anyone.

This project is one of the components we have chosen to release; our educational
platform and client applications are proprietary. Learn more at
[ayode.institute](https://ayode.institute).
