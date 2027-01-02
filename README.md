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
**route-planner** agent through Klipspringer. That agent reads the prompt, the
machine and the capability catalog, and returns a **route**: the states this
change traverses, the agent and objective for each, and the machine's edges
among them. The machine — not the route — owns each state's exit evidence and
guards, so which edge fires is decided at run time from the evidence the state
actually produced. Hartebeest validates the route against the machine and the
configuration before anything else runs. A route that names an unknown state, an
illegal transition, an undefined agent, or no terminal state is refused.

Hartebeest never edits a target repository and never selects a model. Klipspringer
owns execution and evidence; [Blesbok](https://github.com/ayode-institute/blesbok)
owns provider routing. This project is public MIT software; private configuration,
provider credentials and instruction repositories belong outside it.

**Status.** The configuration document, the instruction packets it references,
the capability catalog derived from a role tree, the declared state machine and
route validation (R1–R12 and R14) are implemented and tested. `hartebeest plan`
freezes the inputs, launches the configuration's planner through Klipspringer,
and records either the accepted route or a refusal with its rule and step.
`hartebeest run` then executes the accepted route one instance per visit — a
re-entered state is a new visit with its own instance directory — and `status`
reads the run's journal. Everything in
[docs/design.md](docs/design.md) M0–M7 is implemented and tested (M7 is route
worktree preparation). Hartebeest itself exposes no MCP server or MCP tool
surface; its `mcp` configuration describes servers Klipspringer launches for
route steps, and its puku preflight probe is a client of puku's MCP endpoint.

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
bin/hartebeest projection --config examples/agents.json
bin/hartebeest materialize --role <agent> --packet examples/roles/<agent> \
  --pool examples/roles --root <run>/root
bin/hartebeest machine validate --machine examples/machine.json
bin/hartebeest machine checks
bin/hartebeest machine resolve --machine examples/machine.json --state <state> \
  [--evidence NAME=PATH ...] [--evidence-dir DIR] [--explain]
bin/hartebeest route validate --machine examples/machine.json --route <route.json> \
  [--config examples/agents.json] [--special-agent NAME] [--prompt "<operator prompt>"]
bin/hartebeest plan --config examples/agents.json --machine examples/machine.json \
  --cwd /path/to/checkout --state-root ~/.local/state/hartebeest \
  --storage-root ~/eland \
  --sassaby-root /path/to/mount --planning-issue owner/project#42 \
  [--tracker-locator group/project!42] \
  --prompt "Resolve issue #42 from repo"
bin/hartebeest run --route <run>/route.accepted.json --accept evidence --storage-root ~/eland
bin/hartebeest status --run <run> --storage-root ~/eland [--json]
bin/hartebeest status --ready-file <step>/ready.json [--json] [--klipspringer PATH]
bin/hartebeest resume --run <run> --accept evidence --storage-root ~/eland
bin/hartebeest archive --run <run> [--stop]
bin/hartebeest env --run <run> --step <step>
bin/hartebeest steer --run <run> --text "<instruction>" [--interrupt]
bin/hartebeest steer --ready-file <step>/ready.json --text "<instruction>"
bin/hartebeest pause --ready-file <step>/ready.json [--klipspringer PATH]
bin/hartebeest pause --run <run> [--klipspringer PATH]
bin/hartebeest resume --ready-file <step>/ready.json [--klipspringer PATH]
bin/hartebeest stop --ready-file <step>/ready.json [--force] [--timeout 30s]
bin/hartebeest forgive --run <run> --step <step> --reason "<why>"
bin/hartebeest repin --run <run> --reason "<why>"
```

`steer --ready-file` recovers the run from the ready path (`<run>/ready.json`
for a plan, `<run>/steps/<step>/ready.json` for a route step), so a caller that
observes a live instance does not have to know the run directory. `stop
--ready-file` verifies the pid is the Klipspringer for that step's own
`launch.json` (a stale ready file whose pid was reused by another run is
refused), sends SIGINT, waits, optionally SIGKILLs, and prints a JSON result
with `pid`, `readyFile`, `runDir`, `outcome` and `message`; an expected refusal
is a result, not a command failure.

`pause` and `resume --ready-file` hold and release a live planning or route-step
instance at its next response/tool boundary without freezing any process. They
call Klipspringer's `pause`/`resume --ready-file` control, which posts the
launcher-authenticated Blesbok liveness control and publishes or clears the
boundary gate. The resume control is selected by `--ready-file`; the existing
`hartebeest resume --run <run> --accept evidence` continues a stopped route.

`status --run <run> --json` prints the run report as JSON (`runId`, `route`,
`issueDir` when storage layout is enabled, `entries`, `state`, `lease`,
`leaseError`). `status --ready-file PATH --json` prints a read-only report for
one live planning or route-step instance: the route journal position (`state`,
`agent`, `outcome`, `reason`; these journal fields are populated only for
route-step instances whose journal has the step entry — a live planning instance
has no journal and reports Klipspringer/ready-file status only) plus the
Klipspringer status of its processes, pause gate, pause classification
(`pauseState`: `none`, `pending`, `effective` or `unknown`, with
`pausePendingOn` naming an active `modelRequest` and/or `tool`), the current
Sassaby `@control` state (`controlState`, `controlPendingOn`) and flat audit
path (`controlAuditPath`), active tool calls and Blesbok agent liveness snapshot
(`klipspringer`, or `klipspringerError` when that status command fails). This is the status path
Eland collects through Hartebeest; it reaches Klipspringer only through
Klipspringer's CLI.

Exit codes: `0` success; `1` route refusal or ordinary error; `2` malformed
invocation or usage error; `machine resolve` uses `3` when no edge is satisfied
and `4` when more than one edge is ambiguous.

`hartebeest help` lists the command surface. `bin/hc` (`utilities/hc`) is the
repository's own instruction compiler; `make hc` builds it. Its commands are
`hc validate`, `hc compile`, `hc create-projection` and `hc help` (flags
`--root`, `--machine`, `--output`, `--force`). `hc compile` writes
`agents.json`, `machine.json`, `catalog.json`, `projection.json`,
`provenance.json`, `context/` (`repository.md`, `workflow.md`), optional
`board/`, and `packets/` under `.build/hc/` (or `--output`), rewriting role
entry/exit schema paths to the compiled packets; `make hc-check` verifies the
checked-in `.agents/` tree. A repository may use
`.agents/state-machines/<name>.json` (selected with `--machine NAME`) or the
legacy `.agents/machine.json` when `state-machines/` is absent, never both.

## Planning

`hartebeest plan` writes one run directory. Without `--storage-root` it is under
`<state-root>/runs/`; with it, the run directory is
`<storage-root>/<project>/<issue>/logs/<run-id>/`:

| Artifact | Content |
|---|---|
| `agents.authored.json` | the exact configuration document that was validated |
| `agents.projection.json` | the Blesbok-safe projection handed to Klipspringer (D1) |
| `catalog.json`, `machine.json`, `prompt.txt`, `planner.packet.json` | the frozen planning inputs, each with a SHA-256 in `inputs.json` |
| `inputs.json` | the manifest of every frozen input and its digest, including the preparation record |
| `inputs/preparation.json` | the complete preparation attempt record, frozen once; at the run root without storage layout |
| `planning.prompt` | the exact prompt the planner was given |
| `launch.json` | the Klipspringer run-configuration envelope |
| `launch.log` | the Klipspringer launch log |
| `planning.json` | the planning receipt: run id, issue reference, registry leaf, frozen announcement and the bounded preparation summary naming the frozen record and its digest |
| `ready.json`, `reply.raw`, `reply.json` | the attested session identity and the planner's raw and extracted answer, preserved as they arrived |
| `route.accepted.json` | the accepted route object with `prompt` filled by the harness from the exact bytes frozen in `prompt.txt`, the frozen per-issue announcement when the repository enables board automation, and each step's machine-declared `workloadCGroup` and `concurrencyLimitGroup` controls |
| `refusal.json` | the refusal kind, rule, offending step, bound reply digest and reason |
| `failure.json` | present only when planning itself failed before a route or refusal existed; preparation failure has kind `preparation` and its P rule |

With `--storage-root` (absolute; the fleet uses `~/eland`), every frozen input
from the planner manifest is filed beneath `<run>/inputs/` — including
`preparation.json`, `agents.authored.json`, `agents.projection.json`,
`catalog.json`, `machine.json`, `prompt.txt`, optional `surface-manifest.json`
and `report`, `planner.packet.json`, `planning.prompt`, `reply.raw`,
`reply.json`, and the input copy of `route.accepted.json`. The run root also
keeps the execution copy of `route.accepted.json`, `inputs.json`,
`planning.json`, `launch.json`, `launch.log`, `ready.json`, and
`refusal.json`/`failure.json`. The accepted route (or refusal) is mirrored into
`<storage-root>/<leaf-project>/<issue>/plans/<run-id>/`. The run never creates a
global configuration directory: the authored `.agents/` tree stays in the
repository or worktree it came from, and only the exact bytes a run used are
frozen as evidence.

A refusal is a first-class result: it exits non-zero, never starts a step, and
never rewrites the answer.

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
  "program": "/…/checkout/.agents/board/enqueue-transition.sh",
  "programSha256": "…",
  "timeoutSeconds": 30
}
```

The frozen program path is absolute. When the map omits `hook.program`, the
default is `.agents/board/enqueue-transition.sh` under `--cwd`.

The provider and locator are opaque to Hartebeest; a GitLab or Jira locator is
just a different string. `--tracker-locator` names the non-GitHub locator; for
GitHub it defaults to `--planning-issue`. `run` verifies the hook digest and
uses the frozen announcement for every transition, stop, and resume (outcome
`resumed` is announced when a stopped route resumes; `AnnounceEnd` handles
stopped/abandoned endings). A hook failure or digest mismatch is logged and
recorded without undoing the transition. A route with no announcement runs no
hook; there is no process-wide fallback.

## Execution

`hartebeest run --route <run>/route.accepted.json --accept evidence` walks the
accepted route one visit at a time. Each visit gets its own Klipspringer instance
and that agent's own packet — never the catalog, never a sibling's packet — and
must answer with one evidence object naming the artifacts that satisfy the
state's `exit` list. Every artifact must exist, inside the target checkout or
the run directory, and is recorded by SHA-256.

- A missing or invented evidence name stops the route at that step; the journal
  records the stop and the reason.
- `journal.jsonl` is append-only and hash-chained: from-state, to-state, step,
  agent, evidence digests and the instance run directory. Opening a journal
  verifies the chain and refuses a broken one; one writer holds
  `journal.jsonl.lock`, and a second `run`/`resume` on the same run is refused.
- `resume` re-enters the same route and skips only the steps the journal records
  as completed; it never repeats a completed step.
- Each step writes `<state-dir>/progress.json`: the semantic actual-progress
  record. Only changed artifact digests, completed tool calls, completed
  assistant turns and route transitions increment `progressSeq` /
  `lastProgressAt`; stream deltas, liveness heartbeats and tool starts never do
  (stream activity remains in `lastActivityAt` for analysis). The record also
  carries the open tool and its age, the effective idle/tool budgets, the next
  timeout deadline, and the route `maxDurationAt` deadline.
- A step stops at once when its instance declares itself `dead`, when a
  supervisor reports it not alive, or when semantic progress is older than
  `--idle-timeout` (default 20m). A `stalled` liveness verdict is overridden to
  `working` only while an unclosed tool call is inside its execution budget:
  `--tool-timeout` (default 1h, or the machine state's `toolTimeout` Go-duration
  override). An open tool past that budget stops as a structured
  `idle-timeout`. Stale liveness (older than 40s at the default 10s cadence) is
  treated as absent and falls back to the snapshot/frame window unless the
  verdict is `dead` or the supervisor reports death. `--max-duration` is a hard
  wall-clock deadline for the route attempt (defaulting to the plan's frozen
  value); reaching it stops as `max-duration`. Both timeout reasons are recorded
  as workflow suspension reasons rather than `failure`. A deliberate pause holds
  the wait indefinitely: paused time is excluded from the semantic idle budget,
  the checkpoint nudge stays silent, and a supervisor reporting the process gone
  still declares the instance `dead`. Eland's watchdog marker
  (`<state-dir>/watchdog.json`) carries the same structured reasons when Eland
  stops the live step itself.
- The configuration, machine and projection are re-verified against the digests
  frozen at planning time; a changed input refuses the run.
- Every completed or stopped route visit appends one `@state` row to the issue
  leaf after the local journal commit. `journal.jsonl` stays authoritative; the
  row's `from`/`to` name the transition, a terminal row sets `terminal: true`,
  and a stopped visit writes `from == to` with `outcome: "stopped"`. A Sassaby
  append that fails is logged and skipped, and `status`/`resume` reconcile the
  missing rows from the journal.
- Per-step evidence and the final verdict are mirrored into
  `evidence/<run-id>/`; the raw instance directories stay under
  `logs/<run-id>/steps/`.

### Route worktree preparation

Every `hartebeest plan` performs a top-level route/worktree preparation lifecycle
at the absolute `--cwd` after creating the run directory and before writing the
planning launch envelope or launching the planner. This is separate from role
packets: the worktree root may carry independently optional `environment.sh`,
`init.sh` and `de-init.sh`. Special agents run no role lifecycle hooks, and the
ordinary role-hook behaviour introduced by #115 is unchanged.

The launch-path order is fixed:

1. Validate the three top-level scripts without requiring a packet manifest.
2. Acquire the preparation lock, serialising retries and concurrent worktree
   preparation.
3. Source `environment.sh` in the worktree root and capture its exported-name
   delta, with values represented only by digests and lengths.
4. Verify route-configuration containment and provenance.
5. Run `init.sh`, when present, under the same lock.
6. Prepare and verify the puku index and record provider and stack-graph state.
7. Verify the paths of MCP servers permitted to the planner and probe puku's
   HTTP MCP readiness.
8. Seed or validate the issue event log and append the preparation event.
9. Write the preparation record, freeze it as a run input, and only then build
   and launch the planner.

A failure in this sequence aborts planning before Klipspringer starts;
`failure.json` has kind `preparation` and the applicable P rule. Preparation is
default-on and fail-closed: an optional script's absence skips only that script,
not the deterministic config, index, provider, MCP or event-log checks. The lock,
scripts and preparation commands are time-bounded; timeout and cancellation
terminate the whole process group.

The route configuration must be a regular file contained in a Git worktree. A
tracked configuration must be clean at the worktree `HEAD`. An untracked
configuration is accepted only with verified `hc` provenance: the manifest,
every listed output digest and every current source digest must agree. An unexplained or
changed file refuses preparation. **Preflight only verifies a tracked-clean
configuration or its provenance; it never materializes configuration. The
harness/Eland owns materialization of `agents/hartebeest.route-noentry.json`.** `hc
compile` writes the provenance manifest; creating a projection alone does not.

`PUKU_HOME` is the operator's absolute exported value when present, and
otherwise `<preparation-root>/puku-home`; the record names its source as
`operator` or `preparation`. It is a refused top-level environment-delta name,
as are operator environment names and the reserved harness prefixes. Launch
values compose top-level delta, then any ordinary role delta, then a
preparation-pinned `PUKU_HOME`, then operator entries, so the operator always
wins and an operator-exported `PUKU_HOME` is never displaced. The frozen
top-level delta and pin reach the planner, ordinary steps and all special-agent
launches.

A missing puku index is built and a stale index refreshed; preparation then
requires an index at the worktree `HEAD` and records its path, commit and digest.
Provider readiness or explicit unavailability and stack-graph tool state are
recorded. For each planner-permitted MCP server, its declared path must remain
inside the worktree. Preflight probes puku's HTTP MCP once for each server name
in the planner's permitted MCP list (it launches `puku mcp` for each such name,
not that server's own command) and requires HTTP 200 with a JSON-RPC
`initialize` result within its bound; when no MCP server is permitted,
preparation performs no puku probe. Preflight does not build or start declared
MCP servers; Klipspringer builds them at step launch.

With storage layout, the preparation root is
`<issue-dir>/state/preflight/<worktree-digest-prefix>/` and the event log is
`<issue-dir>/events.log`; legacy layout uses `<state-root>/preflight/<prefix>/`
and `<state-root>/events.log`. An absent event log is seeded with exactly this
header and one blank line; an existing log must begin with the same bytes:

```text
# Issue event log — <IssueRef>
# Append-only. Format: <UTC RFC3339> <KIND> <source>: <event> | evidence=<pointer>
# Do not rewrite prior entries; append a new line for later facts.

```

Every preparation attempt writes an attempt record to `preparations.jsonl` and
replaces `preparation.json`. An `events.log` row is appended only after the
event log has been validated/seeded and the attempt record written (a `PREPARED`
row on success); early preparation refusals write no event-log row. Successful
run-start verification appends a `PREPARED / verification verified` row, and
terminal de-init appends a `DEINIT` row. Preparation neither moves nor
reformats an existing log, and it refuses a symlink, non-regular or inaccessible
file, or a different header.

The preparation root holds an atomically replaced `preparation.json` and an
append-only `preparations.jsonl`, both mode `0600`. Each attempt records its run,
issue, worktree and `HEAD`; script paths, modes and digests; environment names,
digests, refusals and delta identity; configuration source, digest and
provenance; `PUKU_HOME`; index path, digest and commit; provider and MCP status;
event-log action and header digest; command argv, status, flags and duration;
stream digests and lengths; de-init state; notes; and any failure kind, rule and
message. **No environment value or command stdout/stderr text is retained.** The
record is bounded at 1 MiB.

The successful attempt's complete record is frozen once as
`<run>/inputs/preparation.json` with storage layout, or
`<run>/preparation.json` otherwise, and is entered in `inputs.json`.
`planning.json` carries only its summary: the frozen record path, digest and
size, worktree and `HEAD`, config and script digests, delta digest, puku home and
source, index identity, events path and start time. Execution authenticates and
cross-checks that frozen input before the first visit, re-sources the environment
and compares its name set, and verifies the frozen config, scripts and index.
The attempt log is not a substitute source; resume does not re-probe provider or
MCP readiness.

Top-level `de-init.sh` is different from ordinary role de-init: execution runs
it once, best-effort, only after the machine reaches a terminal state. It uses a
fresh context and the preparation lock, tolerates incomplete init, and records
the outcome in the journal, `<run>/preflight.deinit.json`, the attempt log and
event log. Suspension and resume before a terminal run nothing, the marker
makes a later terminal visit a no-op, and de-init failure does not reverse a
terminal outcome. **Worktree retirement is not a de-init trigger; the
harness/Eland owns worktree-retirement cleanup.**

### Role lifecycle

An ordinary role packet may carry `environment.sh`, `init.sh` and `de-init.sh`
beside its role contract. Each is independently optional; an absent script is a
no-op and adds no journal row. Route planning and all four special-agent roles
never run these scripts. They are process lifecycle scripts, unrelated to the
state-transition hook below or to board announcement hooks.

For an ordinary step the order is: validate the step, source `environment.sh`,
run `init.sh`, encode and launch Klipspringer, wait for the agent, stop the agent
and MCP-owning instance, run `de-init.sh`, then finalize evidence. `init.sh` runs
with the worktree as its working directory immediately before launch. A source
or init failure, cancellation or timeout prevents launch. De-init runs after a
normal completion and after every post-init failure, timeout or cancellation,
including a failed init; it must therefore be safe when init did not complete.
Its own failure is journaled but does not turn an otherwise successful step into
a failure. A declared de-init runs even when init is absent; a source failure
starts neither.

The source wrapper is a controlled `bash --noprofile --norc` shell in the
worktree root. It captures `env -0` before and after sourcing, under `set -e`.
The added, changed and unset exported names are sorted and recorded with value
digests, not values. A script that exits, execs or fails a command before the
after-capture is a `lifecycle.environment` failure. The per-visit capture
directory is cleared before each attempt and removed immediately after the
comparison, including on failure.

One delta has three renderings:

- added and changed names become `NAME=VALUE` launch overrides and unset names
  are removed from Klipspringer's inherited base before harness entries apply;
- the envelope's `child-environment` receives `NAME=replace:VALUE` and
  `NAME=unset`, after operator policy entries; Klipspringer applies that child
  environment to its MCP build/start and agent children;
- init and de-init receive Hartebeest's inherited environment minus unset names
  plus added and changed values, never the session password, broker token or
  operator-only entries.

Hartebeest never calls `setenv` for a role script. Names beginning `KLIP_`,
`KUDU_`, `SASSABY_` or `HARTEBEEST_`, and names declared by operator launch or
runtime policy, are removed from the delta and named in `lifecycle.environment`
as refused. Thus harness credentials and operator `PATH` always win. Otherwise
an exported `PATH` replaces the inherited child `PATH`; a sourced
`prepare-environment.sh` can derive `ROOT_DIRECTORY` from `$PWD`, the worktree.

Every `lifecycle.environment`, `lifecycle.init` and `lifecycle.deinit` journal
record carries the script name and SHA-256, exit status, duration, timed-out and
canceled flags, and the SHA-256 and byte length of stdout and stderr. **No
script's output text is retained or journaled.** A redaction set made from delta
values cannot cover secrets already in Hartebeest's inherited base environment;
removing the text surface is the secrecy rule, so a failed script is diagnosed
from its status and digests. Environment and de-init default to two minutes,
init to ten minutes. Cancellation and timeout signal the whole process group,
allow a five-second grace period, then kill it. De-init uses a fresh context so
cleanup still runs after cancellation.

Scripts must be idempotent and lock-aware when concurrent visits could share
state. For example, a puku refresh can serialize itself:

```sh
exec 9>"${XDG_RUNTIME_DIR:-/tmp}/role-puku-index.lock"
flock 9
puku index refresh
```

### The state-transition hook

Each state may name `onExit`: `reply-validator` (the default), `none`, or
`transition-validator` when the configuration declares that special agent. After
a node answers, the hook may pass, or hand the same node one instruction and let
it answer again. It may not alter evidence, choose an artifact, change routing or
complete the step. The hook has a bounded instruction loop (`maxHookInstructions
= 2`): a shape refusal is re-asked before its limit, while a
`transition-validator` that issues two `instruct` decisions lets the last
mechanically valid answer pass without another judge call. A judge invocation
error records `hook-failed` and passes the answer through. `onExit: "none"` still
runs the deterministic reply-shape check. The validator does not reject unknown
`onExit` strings; only `"transition-validator"` is special-cased when that
special agent is configured, and anything else uses the reply validator.

### Convergence and handoff

A state may declare a `convergence` policy: when the same finding identity appears
in `after` consecutive reviews, the router takes the declared `route` state instead
of the verdict's edge. A finding's identity is either the member named by `id`
(for example `"id": "id"`) or, when the policy declares `fingerprint`, the
canonical JSON tuple of the values of the ordered member list it names (for
example `"fingerprint": ["class", "scope"]`). A policy declares exactly one of
`id` and `fingerprint`; a finding missing a named member, or carrying `null`
there, has no identity for that review. The convergence is recorded as a
`convergence` object on the routed journal row (`evidence`, repeated `findings`,
`after`, `route`) even when its route equals the verdict edge's destination, and
the state it enters receives a convergence notice in its prompt naming the
repeated identities. A step's answer may carry a handoff brief naming the state
the evidence routes to and the agent named there; a malformed brief, or a brief
for a non-admitted agent, stops the route. A machine may set `requireHandoff`, and
`maxVisits` / `onExhausted` decide where an exhausted walk goes.

### The archivist

When a route stops, Hartebeest launches the configuration's `agent-archivist`
against the stop facts and publishes the result to the issue's
`state/archivist.md`; a configuration without that packet fails the archive.
`hartebeest archive --run DIR [--stop]` is the backfill path for a run whose
archive was not written.

## Storage

Storage v2 puts one issue's whole record under its leaf project and number.
Eland's storage root also holds `registry/`, the Sassaby backing store and
supervisor-level logs; a Hartebeest run creates only the subtree below it:

```
<storage-root>/
└── <leaf-project>/<issue>/
    ├── logs/<run-id>/              # raw journal, payloads, telemetry, console
    │   ├── inputs/                 # every frozen planner input, report, preparation record
    │   ├── steps/<step-id>/        # one raw instance directory per visit
    │   ├── hooks/<visit>.json      # announcement hook records
    │   ├── telemetry/              # tool telemetry for the run
    │   ├── issue.json              # explicit issue address (version 2)
    │   ├── registry-leaf.json      # the registry leaf the run serves
    │   └── steers.jsonl            # sidecar steers until folded into the journal
    ├── plans/<run-id>/             # accepted route, planning record, reply
    ├── evidence/<run-id>/          # verdict and per-step evidence copies
    └── state/                      # lease.json, lease-choices.json, workflow.json,
                                    # decisions/<run-id>.json, archivist.md, plus
                                    # shared liveness.json and supervision.json
```

Step instance directories also hold `arbiter/<safe-correlation-id>/`
(`prompt.txt`, `launch.json`, `decision.json`) for questions routed to the
arbiter. `<run>/hooks/<visit>.json` records announcement attempts.

`<leaf-project>` is the registry address's project (dots become hyphens, for
example `codermerlin-academy-backend`), and `<issue>` is the decimal issue
number. Hartebeest derives the layout from the canonical issue; it does not
accept a global configuration directory. `state/liveness.json` and
`state/supervision.json` are produced by Blesbok and Klipspringer; Hartebeest
only reads them.

Klipspringer receives the issue `state` directory and the run's `telemetry`
directory explicitly, and its existing `--state-root` is set to the per-step raw
directory under `logs/<run-id>/steps/`. When `--storage-root` is absent the
legacy `<state-root>/runs/<run-id>` layout is kept, so old runs still resume.

### `@state`

The issue leaf carries one append-only collection Hartebeest owns. `<leaf>` is
the **registry** leaf, not the storage issue directory:
`<registry-root>/<project>/<dd>/<dd>/<dd>/<dd>/<project>-<8 digits>`, where
`--registry-root` defaults to `$XDG_STATE_HOME/registry` or
`~/.local/state/registry`. The run's leaf follows the issue the route selects and
is persisted in `<run>/registry-leaf.json`.

| Field | Meaning |
|---|---|
| `v`, `seq`, `ts` | row version, monotonic sequence in the leaf, and instant |
| `issue`, `run`, `host` | canonical issue, Hartebeest run, and host |
| `step`, `agent`, `instance`, `agentRun` | the visit and the Klipspringer instance that served it |
| `from`, `to` | the route states the transition left and reached |
| `outcome` | `completed` or `stopped`. A route that ends at a declared terminal records a `completed` row whose `to` names that terminal and whose `terminal` is true. |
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
| `choices` | the durable `(choice, option, span, leases)` bindings selected for open or previously bound choice spans |
| `pending` | present when `lease-pending`: requested `keys`, `blockers` (resource, lease id, holder identity, expiry, fence), `candidates` (each complete option key set with its own blockers), `tickets` and top-level `ticketId`/`position`/`waitersAhead`/`ticketExpiresAt` for the queued Kudu ticket, `attempt`, `since`, `deadline` and `overdue` (true once the deadline has passed while the wait continues) |

The writer records `none` from the first step onward, so a reader can
distinguish "no lease held" from a missing record ("not recorded"). Lease TTL
defaults to 15 minutes; `--lease-retry-interval` defaults to 10s and
`--lease-pending-timeout` defaults to 30m (a negative value disables the
overdue marker). A route
tries a direct Kudu `Acquire`; on a held-resource denial or a queue-required
refusal (an overlapping waiter from another route is ahead), it enqueues a Kudu
FIFO ticket and polls `Claim` with bounded backoff. It records `lease-pending`
with the ticket id, position, waiters-ahead count, ticket expiry and blockers
rather than stopping, and the leaf is not marked suspended. The holder renews
the ticket's wait TTL while it waits, cancels stale tickets for other lease
choice candidates when one candidate grants, and cancels a pending ticket on
cancellation or final release. The retry interval and pending-timeout marker are
launch parameters (`--lease-retry-interval`, `--lease-pending-timeout`). Crossing
the pending timeout marks the wait `overdue` but does not stop the route,
release held keys or cancel the queue ticket: the same step keeps its Kudu
position until the ticket grants or the route is cancelled. Cancellation is a
clean stop whose reason names the blocking key, holder and ticket state. A write
failure is logged and never fails the route; the reader then reports "not
recorded" rather than a guessed value.

A route may replace fixed keys on a span with a generic **N-way lease choice**:
`leaseChoices` declares named sets of complete option key sets (N >= 1), and a
`nodeLeases` span references one with `choice` (optionally `option` to restrict
it, or `reuse` to share an earlier span's binding). Each distinct-consuming span
binds a different option by default; the executor tries each eligible complete
option key set atomically rather than flattening options, persists the chosen
binding in the journal, the lease record and `state/lease-choices.json` before a
step starts, and exposes the active open binding to the step as the JSON
environment variable `KUDU_LEASE_CHOICES` (`choice set -> {option, leases}`);
when multiple distinct-consuming spans of the same choice set are simultaneously
open and bound to different options, the JSON also carries an `"all"` array of
those bindings. Bindings survive loop re-entry, resume and replay and are never
re-rolled. The existing fixed `leases` span shape remains valid and unchanged.
The node-lease schema is `nodeLeases` entries with `id`, `fromNode`,
`throughNode`, `atNode`, `leases`, `choice`, `option`, `reuse`, and
`exitWhen.outsideStates`; `leaseChoices` maps a choice name to options, each
with its own complete lease keys. Lease allow entries support an exact key or a
trailing-`*` prefix. Legacy per-step `locks` are checked only for non-empty
unique keys; the per-agent `leases` allow-list is applied to `nodeLeases` spans,
not to legacy `step.Locks`.

A lease span is a **region of the walk**, not a pair of one-shot flags. A
`fromNode`..`throughNode` span opens on entry to `fromNode`, stays open while the
current state can still reach `throughNode`, and closes on the first transition
to a state that cannot reach it. A loop that returns to `fromNode` therefore
keeps the same lease across every pass; `onExhausted` needs no special case,
because it is just a state that either can or cannot reach the span end.

A `fromNode`..`throughNode` span may optionally add
`exitWhen: {"outsideStates": [...]}` to state an explicit allow-list of states
in which it remains open. Entering any state absent from that list closes the
span for the epoch even when `throughNode` is still reachable through a rework
loop (for example leaving the contiguous `deploying`/`deploying-validation` path
for `disposition` or `planning`), and a later fresh entry to `fromNode` reopens
it with a new acquisition. `outsideStates` must be non-empty, name only states
the route declares, and include both `fromNode` and `throughNode`; `exitWhen` is
refused on an `atNode` span. Omitting `exitWhen` keeps the default
terminus-reachability rule.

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

The writer also publishes the version-2 workflow snapshot beside the lease
snapshot. It is separate from the route machine and from the liveness verdict.
The machine declares `terminalStates` and `holdingStates`; the snapshot records
the current state, its kind, and whether execution is running, suspended or
terminal.

```json
{
  "v": 2,
  "ts": "2026-12-21T10:00:00Z",
  "issue": "owner/project#42",
  "run": "<run-id>",
  "step": "disposition-1",
  "instance": "step-1",
  "state": "disposition",
  "stateKind": "holding",
  "workloadCGroup": "default",
  "concurrencyLimitGroup": "standard",
  "status": "suspended",
  "suspension": {
    "reason": "decision",
    "since": "2026-12-21T10:00:00Z",
    "question": "...",
    "finding": "...",
    "decisionRef": "/run/state/decision.json"
  }
}
```

| Field | Meaning |
|---|---|
| `v` | record version (2) |
| `ts` | snapshot writing instant (RFC3339Nano) |
| `issue` | optional canonical issue address |
| `run` | required run id (the decoder refuses a record without it) |
| `step`, `instance` | optional current step and Klipspringer instance |
| `state` | the declared machine state the route is in (required) |
| `stateKind` | `work`, `holding` or `terminal` |
| `workloadCGroup` | the state's declared cgroup resource profile key, when declared |
| `concurrencyLimitGroup` | the state's declared concurrency limit group key, when declared |
| `status` | `running`, `suspended` or `terminal` |
| `suspension` | present only while suspended: `reason`, `since`, `question`, `finding`, `decisionRef`, and optional `lease`/`dependency` attributes |
| `terminal` | present only when terminal: `outcome`, `delivered`, and `authorizedBy`/`reason`/`decidedAt` for authorised non-delivery |

`needs-human`, `failed`, `waiting-for-lease` and `waiting-for-dependency` are
not states. They are suspension reasons: `question`, `decision`, `failure`,
`lease` and `dependency`. A route suspended at a work state is `suspended`; a
route in a declared holding state is both `holding` and, when halted, `suspended`.

There can be more than one declared terminal state (`terminalStates` is a list;
this repository uses `closed`). A route becomes terminal only when `delivered`
is true or a non-delivery `outcome` is backed by an authorised
`human:`/`policy:` decision.
The terminal state's agent persists `route.closed` with `outcome` and
`delivered`; the writer refuses a completion that has neither delivery nor
authority. There is no `completed`, `abandoned` or `needs-human` workflow state.

A lease denial records a `lease` suspension with the pending keys, holder,
expiry, retry count, queue ticket fields (`ticketId`, `position`,
`waitersAhead`, `ticketExpiresAt`) and `overdue` once the timeout marker has
passed. A decision-required stop records a `decision` or `question`
suspension. A launch declared with `--depends-on REF` checks that dependency's
workflow record before the first visit: it proceeds when the dependency reaches
`--wake-when` (`terminal` by default, or a completion outcome), records a
`dependency` suspension while it waits, and records a `decision` suspension when
the dependency closed short of the declared wake condition. The wait is
journaled as `dependency-wait`, which replay ignores: it is not a visit and
spends none of the entry state's budget. A dependency with no recorded workflow
state is unrecorded, never assumed.

A machine state may also declare an in-place **suspending edge**: an edge with
`to` naming its own state, at least one `when` guard, no `requires`, and a
`suspend` block naming `reason: "dependency"`, the `evidence` document and the
dotted fields `dependsOn` and `wakeWhen` (plus optional `finding`). When its
guards match, execution stops in that state with a `dependency` suspension built
from those fields instead of transitioning or completing the visit: the route
spends no state visit and replay re-enters the same state after the dependency
wakes. `dependsOn` may name an existing issue workflow or an explicit
`NEEDS-TRACKER` reference, which stays parked until an operator resumes it.

A refused question from Klipspringer is read from the step's versioned
`escalation.json` when present; that record is authoritative and carries the
question, decision, reason, owner and a `correlationId`. The older
`question.json`/`query.response.json` pair is a fallback for steps that predate
the contract. The suspension's `decisionRef` points at the escalation record, and
the route is suspended at the current state even when the hard stop surfaced as
an infrastructure exit.

When the configuration declares the optional `arbiter` special agent, Hartebeest
opens a per-run question callback socket and passes its path and a bearer token
into each step's Klipspringer environment. A question is routed to one one-shot
arbiter Klipspringer instance, launched for that question with its own packet,
state root and log, and given a read-only view of the step's run and evidence
trees. The arbiter answers with an evidence path, escalates, or returns `stop`
with a required reason; it has no owner authority, no question tool and no write
access. The whole arbiter leg has a
five-minute budget. A timeout, launch failure, malformed answer or explicit
escalation returns a refusal to the step, which then writes the escalation and
stops. With no arbiter configured Hartebeest opens no callback socket and the
question tool escalates directly to the owner.

`--decision-file` supplies the authorised decision record. It is validated,
copied to `<issue-dir>/state/decisions/<run-id>.json`, and logged in the journal
before the route resumes. Storing it per run prevents a decision from a
superseded route being inherited; an `answer` or `revise` recorded while a state
was suspended also carries that state and is rendered only into that state's
prompt. When the suspension names an escalation correlation, the decision must
carry the same `correlationId`; a mismatch is refused. A question answer, a
revision, a repair, or a non-delivery disposition all travel through that record;
the terminal agent records the outcome and the writer checks it against the
decision.

## The state machine

A **machine** is version 2. It declares `terminalStates` and `holdingStates`; a
state not named in either is a work state. No state name is special. A state with
no exit evidence is refused (an ungated transition), one that cannot reach a
terminal state is refused (a dead end), and one nothing reaches from `start` is
refused (decoration). `onExhausted` must name a holding state: a bound that is
hit has not achieved the goal, so it escalates rather than closing. `maxVisits`
bounds a loop, so a fix cycle is expressible without permitting an unbounded
route.

A state may declare `mayAdvanceHead: true` when completing it may legitimately
change the worktree HEAD (for example an implementing state that commits a
candidate). When preflight is active, Hartebeest observes HEAD before and after
the visit. A change in a state without the declaration stops the route; a
declared change is journaled as exact `worktreeHead.before` / `after` commits.
On resume, a frozen preparation whose head differs from the current worktree is
refreshed to the current head only when the journal proves a chain of declared
completed-state transitions from the frozen head to it, and the
`preparation.refreshed` row records the transition. An external or unproven HEAD
change still fails preflight `P3`.

A state may declare `workloadCGroup` and `concurrencyLimitGroup` as explicit
resource-control keys. Both values are opaque identifiers matching
`^[a-z][a-z0-9_-]{0,63}$`; they carry no ordering or prefix meaning. Hartebeest
copies them into every accepted route step and writes the current state's values
into `workflow.json`, where Eland looks them up in `workloadCGroups` and
`concurrency.limitGroups` without inspecting state names.

A machine may also declare client-owned step `budgets`: each budget names a
`targetStep` (a declared state), a positive `limit`, and optional `description`
and `waivable` fields. `targetStep` is counted from completed visits recorded by
that state's accepted exit evidence; a requirement with `check: "budget:<id>"`
refuses entry once the completed visits reach `limit`. `waivable` is accepted in
the schema but currently has no routing effect. For example:

```json
"budgets": {
  "planning-visits": {"targetStep": "planning", "limit": 4, "description": "planning visits"}
}
```

`maxVisits` bounds a loop by completed visits plus work-caused stops (not
infrastructure stops, which do not spend the retry budget); `advance` routes to
`onExhausted` only when entering a state whose completed-visit count has reached
the bound. A pre-visit exhausted-state branch suspends via an infrastructure stop
instead of routing to `onExhausted`. `onExhausted`, when present, must name a
holding state.

A state may declare an `evidence` shape for its exit items: allowed `type`
values are `boolean`, `string`, `number`, `integer`, `object`, and `array`; each
shape names an evidence item in `exit`, declares non-empty fields where
applicable, and is enforced at execution time.

An edge `requires` entry with `check: "evidence"` declares a deterministic
assertion over evidence already in the run history, without a client-specific
probe name in the runtime. It names `evidence` and a dotted `field`; exactly one
comparison applies: `equals` (a JSON literal), `matchesHead: true` (equal to the
current worktree HEAD), or `matchesEvidence` + `matchesField` (equal to a field
of another evidence document). Adding `arrayField` applies `field`/`equals` to
every element of a non-empty array at that path. Every inspected or compared
evidence name must be declared in some state's `exit`. For example:

```json
"requires": [
  {"condition": "reviewer:P1", "check": "evidence", "evidence": "change.built", "field": "status", "equals": "built"},
  {"condition": "reviewer:P1", "check": "evidence", "evidence": "change.built", "field": "head", "matchesHead": true},
  {"condition": "reviewer:P1", "check": "evidence", "evidence": "change.built", "arrayField": "executions", "field": "success", "equals": true}
]
```

The limit and target belong to the client's machine; the router contains no
step-specific budget constants. Legacy probe names `plan-revision-budget` and
`route-cycle-budget` remain only as a compatibility path for machines frozen
before declared budgets; their removal is tracked by Phase 4 (#8935).

A **route** is one planned walk through that machine, produced by the
configuration's special agent — the route planner. It is untrusted: strict
decode, bounded size, validated against the machine and the configuration, and
refused with the rule and the offending step. A route is a graph, not a list:
the planner names the states in scope, the agent and objective for each, and
acknowledges the machine's edges among them; which edge fires is decided at run
time from the evidence the state produced. The planner never takes a step itself.

The route rules are R1–R12 and R14 (R13 does not exist): shape and machine
binding, admitted agents, prompt fidelity, size and state bounds, MCP servers
(R10), lock keys (R11), a frozen `api-check` selection (R12) and lease spans and
N-way lease choices (R14). For R8, the planner harness fills `prompt` from the exact operator prompt
bytes before validation; an externally supplied route validated with `--prompt`
is still refused when its prompt does not match.

The route document is version 2 and carries `prompt`, `machine` (`id`,
`version`, `sha256`), `entry`, `steps`, `edges` in `<from>-><to>` form, a
non-empty `rationale`, and optional `terminal`, `context`, `announcement`,
`nodeLeases`, and `leaseChoices`. Each step requires `agent` and `objective`
and accepts `mcp`, `locks`, `spec`, `workloadCGroup`, and
`concurrencyLimitGroup`. An R12 `spec` must declare `kind:
"api-check-selection"`, non-empty unique `suites` and `scenarios`
(`<suite>#<scenario>`), corpus membership, `derivedFrom.routes`/`stacks`,
optional `escalation{to:"corpus",reason}`, an exact canonical `digest`, no
narrowing of the surface manifest proposal, and an `mcp` list containing
`"api-check"`.

`examples/` is illustrative and self-contained: three example roles, their
packets, the catalog derived from them, and a configuration that references all
three. Provider names, models and credentials are deployment choices; never
commit production values here.

```
valid examples/agents.json
agents 3 implementer route-planner router
route-planner route-planner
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

A Hartebeest configuration is a Klipspringer `agents.json` document with four
Hartebeest-owned nodes beside `providers` and `agents` — `special-agents`,
`instructions`, `capabilities` and an optional `mcp` — plus optional per-agent
`description`, `mcp`, `leases`, `entrySchema` and `exitSchema` fields. The launch
projection removes all of them, leaving `providers` and each agent's
`selection`/`choices`. The accepted `special-agents` keys are `route-planner`
(required), `transition-validator`, `arbiter`, and the legacy `supervisor` alias
(mapped to `transition-validator`). `entrySchema` and `exitSchema` name bounded
JSON Schema draft files (supported constraints are enforced; unsupported
keywords are refused) checked when a step starts and before its evidence is
finalized, with a steer-based correction loop for invalid evidence.

```json
{
  "special-agents": {
    "route-planner": {"agent": "route-planner"}
  },
  "instructions": {
    "router":       {"packet": "roles/router"},
    "route-planner": {"packet": "roles/route-planner"},
    "implementer":  {"packet": "roles/implementer"}
  },
  "capabilities": {
    "catalog": "catalog.json"
  },
  "mcp": {
    "servers": {
      "api-check": {"path": "tools/api-check", "build": ["make", "build"], "args": ["--mcp"]},
      "puku": {
        "path": "utilities/puku-mcp",
        "build": ["go", "build", "-o", ".build/puku-mcp", "."],
        "ready": "/"
      }
    }
  },
  "agents": {
    "planner": {"mcp": [{"server": "puku", "allowedTools": ["*"]}]}
  }
}
```

### Who reads what

| Node | Consumer | Reads |
| --- | --- | --- |
| `special-agents.route-planner` | the route planner | **the entire catalog** — every role's definition, skills and operations, because planning a route means choosing among all of them |
| `special-agents.transition-validator` | the optional hook judge | **its own packet**, not the catalog |
| `instructions` | each ordinary agent | **one** role definition: its own packet, and nothing else |

Nothing is inlined. A *packet* is a directory holding a `manifest.json` in
Blesbok's version-1 instruction schema plus the files it names — the unit a
Klipspringer launch consumes. A *catalog* is derived from a role tree by
`hartebeest catalog build`: one entry per agent with its mission, its four role
documents, its skill names, and the operations it owns or may call.

### MCP servers

`mcp.servers` defines the servers a configuration knows: each entry names a
clean path inside the worktree, a build command, fixed arguments and an optional
readiness path. Each agent may declare permitted servers under its own `mcp`
field as an array of objects, each with exactly `server` and `allowedTools`:

```json
"mcp": [
  {"server": "ops-console", "allowedTools": ["build_stacks"]},
  {"server": "puku", "allowedTools": ["*"]}
]
```

`server` must name a server defined in `mcp.servers` (names match
`^[a-z0-9][a-z0-9-]*$`), and an agent may not list the same server twice.
`allowedTools` is either exactly `["*"]`, permitting every tool on that server,
or a non-empty list of unique exact non-empty tool names; mixing `"*"` with
named tools is refused. The legacy string-entry form `["puku"]` is refused
rather than converted, so a configuration must use the object form. The
permitted server set used by route validation is derived from these entries, a
route step names a subset of its agent's permitted set, and a step that names
none gets none. Hartebeest writes `mcp.worktree.json` in the visit's instance
directory (name, path, build, args, readiness) and passes it to Klipspringer as
`--mcp-worktree`. At each step launch it also derives a per-step
`mcp.allowlist.json` from the frozen authored configuration for the selected
agent (`{"version":1,"role":"<agent>","allow":[{"server","allowedTools"}]}`),
passes its absolute path as `--mcp-allowlist`, and leaves the Blesbok-safe
projection free of `mcp`. Before a step launches, Hartebeest refuses the step if
any server it declares is absent from or has no allowed tools in that per-step
allowlist, so an MCP declaration cannot silently degrade into a deny-all tool
set. Klipspringer intersects that allowlist with the servers the step actually
starts, grants the matching OpenCode tools, and lists the supplied tools in the
agent's runtime context; see the Klipspringer README for the permission
contract. Klipspringer builds each server from the worktree's
committed HEAD, starts it on loopback and stops it with the step. R10 refuses
an unknown or unpermitted server name.

Before planner launch, preparation checks containment for every MCP server the
planner may use and probes puku's HTTP MCP; it does not build the declared MCP
servers. This repository declares `puku` and permits it for `planner`,
`plan-reviewer`, `implementer` and `reviewer`. For manual work outside a route
launch, `./prepare-worktree.sh` builds or refreshes the worktree's puku index and
reports provider readiness; `./prepare-worktree.sh --check` verifies it without
building. The `utilities/puku-mcp` wrapper execs the installed puku selected by
`PUKU_BIN` first, else `puku` on `PATH`, pinned to the worktree root, and
Klipspringer appends the loopback `--listen` argument. This repository has no stack-graph provider, so preparation
reports it unavailable and puku provider status reports an empty provider set.

### Role contract

Every role declares one mission line in `role.md` and three documents beside it:
`preconditions.md` (may the agent begin?), `postconditions.md` (when is its work
complete?) and `invariants.md` (what may it tolerate while working?). The mission is
derived from `role.md`; the three documents travel inside the packet, so the planner
and the launcher read the same bytes. The optional `environment.sh`, `init.sh`
and `de-init.sh` scripts beside them are declared and hashed in the same packet;
`hc` checks their Bash syntax and regular-file/mode rules and writes them `0755`.
Materialization copies these three named non-Markdown files with their manifest
digests and executable mode.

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
| a lifecycle script is a symlink, escapes its packet, is unreadable or fails `bash -n` | refused before compile or launch |
| `init.sh` or `de-init.sh` lacks an executable bit in the source role | refused by `hc` |
| a lifecycle environment or init script fails, times out or is canceled | the step stops before agent launch, with a digest-only lifecycle record |
| a packet declares no `role.md` | refused: the role binding must be provable |
| the catalog is missing an agent, or carries one the configuration does not define | refused |
| the catalog was built from a different `role.md` than the packet carries | refused, with the remedy (`rebuild the catalog`) |
| a packet declares only part of the role contract | refused — all three files or none |
| the catalog was built from different contract documents than the packet carries | refused, naming the document and the remedy |
| a role declares no mission line, or more than one | refused at `catalog build` |
| an MCP server path is absolute or its build command is empty | refused |
| an MCP server name does not match `^[a-z0-9][a-z0-9-]*$`, or has an unknown key | refused |
| an agent permits an MCP server the configuration does not define, or repeats the same server | refused |
| a per-agent `mcp` entry uses the legacy string form, lacks `server` or `allowedTools`, or carries an unknown key | refused |
| `allowedTools` is empty, repeats a tool, contains an empty tool name, mixes `"*"` with named tools, or is not the exact `["*"]` wildcard | refused |
| **P1:** a top-level preparation script is not a regular contained file, is a symlink or unreadable, fails `bash -n`, or init/de-init is not executable | preparation refused before planner launch |
| **P2:** top-level `environment.sh` exits, execs or fails before after-capture, times out or is canceled, or its run-time exported-name set differs from the frozen set | preparation or execution refused, naming the changed names where applicable |
| **P3:** the route config is not a regular contained file, the worktree is not Git, an untracked config lacks verified provenance, a tracked config differs from `HEAD`, or an output/source provenance digest mismatches | preparation refused; Hartebeest does not repair or materialize the config. At run start, a current worktree HEAD differing from the frozen preparation is accepted only when the journal records a chain of completed state transitions that the machine declared `mayAdvanceHead`; that path refreshes preparation and journals `preparation.refreshed`. Unproven drift remains refused. |
| **P4:** puku is absent, index preparation fails or times out, or the index is absent or still names another commit after one refresh | preparation refused |
| **P5:** declared stack-graph tooling builds no executable | preparation refused; provider unavailability alone is recorded rather than refused |
| **P6:** the preparation lock cannot be created or acquired within its bound | preparation refused |
| **P7:** `events.log` is a symlink or non-regular, unreadable or unwritable, or does not begin with the required three-line header and blank line | preparation refused, naming the expected and actual first line for a header mismatch |
| **P8:** a planner-permitted MCP server path escapes the worktree, or puku HTTP MCP does not return HTTP 200 with a JSON-RPC `initialize` result within its bound | preparation refused and the probe process group is stopped |
| **P9:** top-level `init.sh` exits non-zero, times out or is canceled | preparation aborted before planner launch with kind `preparation`; a top-level de-init failure is recorded and is not fatal |
| **P10:** the preparation record or `events.log` cannot be written, or the record exceeds 1 MiB | preparation refused |
| unknown top-level node, unknown special agent, unknown field, trailing JSON | refused |

The document is read strictly and its accepted bytes are retained, so a launch
consumes the same document that was validated. References are resolved relative
to the configuration file.

### Repository files

| File | Purpose |
|---|---|
| `.agents/agents.json` | the client's provider, model, agent and MCP declaration compiled by `hc` into the Hartebeest configuration (source and compiled projections are distinct files) |
| `.agents/state-machines/<name>.json` | states, edges, guards, convergence and visit policy; selected with `hc --machine NAME` (legacy `.agents/machine.json` when `state-machines/` is absent, never both) |
| `.agents/board/` | optional board automation inputs including `transition-map.json` and transition hooks |
| `.agents/roles/<role>/` | one role tree: `role.md`, `preconditions.md`, `postconditions.md`, `invariants.md`, and optional `environment.sh`, `init.sh`, `de-init.sh` |
| `environment.sh`, `init.sh`, `de-init.sh` at the worktree root | optional top-level route/worktree preparation scripts; not role-packet hooks |
| `agents/hartebeest.route-noentry.json` | route configuration materialized by the harness/Eland; preflight verifies tracked-clean state or provenance only |
| `.puku.json` | curated documentation and source paths for puku's index |
| `prepare-worktree.sh` | manual index/provider preparation; the planner launch path also invokes deterministic preparation through `internal/preflight` |
| `utilities/puku-mcp/` | wrapper that launches puku's HTTP MCP against the current worktree |
| `<issue-dir>/events.log` | append-only issue events with the fixed three-line header; the legacy layout uses `<state-root>/events.log` |
| `<issue-dir>/state/preflight/<worktree-prefix>/` | preparation lock, puku home, latest record and append-only attempt log; legacy layout uses `<state-root>/preflight/<prefix>/` |
| `<run>/preflight.deinit.json` | terminal-only top-level de-init marker and digest-only outcome |
| `.build/hc/` | derived by `hc compile`: `agents.json`, `machine.json`, `catalog.json`, `projection.json`, `provenance.json`, `context/`, optional `board/`, and one packet per role; untracked |
| `~/.config/hartebeest/runtime.json` | the operator's local runtime policy (`tmpRoot`, `binaries`, `childEnvironment`); optional and never committed |
| `~/.config/hartebeest/config.json` | the operator's local Hartebeest values; optional. `registryDirectory` may reference Eland's: `{"registryDirectory": "${~/.config/eland/registry.json:registryDirectory}"}` |
| `<run>/route.accepted.json`, `<run>/planning.json` | the accepted route and the planning receipt, per run |

Hartebeest's user-level configuration follows the Antelope convention:
`$XDG_CONFIG_HOME/hartebeest/` (defaulting to `~/.config/hartebeest/`). The
legacy paths `~/.config/eland/runtime.json` and `~/.config/hartebeest.json`
remain readable as deprecated fallbacks and emit a warning when used; if both
the standardized and legacy files exist, the standardized path wins.
`HARTEBEEST_RUNTIME_CONFIG` and `HARTEBEEST_LOCAL_CONFIG` still override the
paths explicitly.

The local runtime policy is read by `plan`, `run`, `resume`, `archive`, `env`,
`steer` and `stop`; `HARTEBEEST_RUNTIME_CONFIG` names an alternate file. It is
compiled into every Klipspringer launch as `tmpdir-root` and
`child-environment`. Its `binaries` block names the Klipspringer that performs
the step, and the programs that launch hands to it:

```json
{"version": 1,
 "binaries": {"klipspringer": "/home/operator/projects/klipspringer/bin/klipspringer",
              "blesbok": "/home/operator/projects/blesbok/bin/blesbok",
              "opencode": "/usr/local/bin/opencode"}}
```

A binary path must be absolute and executable. `runtime.json` and the local
`config.json` require `version: 1`; `childEnvironment` entries are objects
`{"name","mode","value"}` with `mode` one of `replace`, `prepend`, `append`,
`unset`, or `pass` and names matching `^[A-Z][A-Z0-9_]*$`. An explicit
`--klipspringer`, `--blesbok` or `--opencode` flag wins over the policy; a
resume with neither `--blesbok` nor `--opencode` keeps the selection its plan
recorded, because the plan was validated against that
runtime. With no policy entry, Hartebeest's built-in name applies.

A `${path:key}` reference is resolved when the local file loads. Only files
under the operator's configuration directories (`~/.config`,
`$XDG_CONFIG_HOME`) are readable, the selected value must be a string, and a
missing file or key is refused by name. `plan` uses `registryDirectory` for
both `--sassaby-root` and `--registry-root` when those flags are omitted.

## Status and versioning

`v0.x`, pre-release: planning, execution, resume and status are implemented and
tested against the design in [docs/design.md](docs/design.md). No compatibility
promise is published yet; a breaking change may land in a minor release, and its
commit message says so. The importable package is
[`materialize`](https://pkg.go.dev/github.com/ayode-institute/hartebeest/materialize);
everything else outside `cmd/` and the executable utilities (`utilities/hc`,
`utilities/puku-mcp`) is under `internal/` and private.

Report problems against the current `main`. [SECURITY.md](SECURITY.md) states what
is supported and how to report a vulnerability privately; [CONTRIBUTING.md](CONTRIBUTING.md)
describes the development checks and the [Code of Conduct](CODE_OF_CONDUCT.md)
governs participation.

## License

MIT. See [LICENSE](LICENSE). Source-file headers carry the ĀYŌDÈ notice and
`SPDX-License-Identifier: MIT`.

## About ĀYŌDÈ

ĀYŌDÈ is a public benefit corporation dedicated to advancing youth through
opportunities in digital education. As part of that public mission, we develop our
internal tooling in the open and release it under the [MIT License](LICENSE), so
that what we build for our own programs can be inspected, reused and improved by
anyone.

This project is one of the components we have chosen to release; our educational
platform and client applications are proprietary. Learn more at
[ayode.institute](https://ayode.institute).
