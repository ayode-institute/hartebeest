<!--
© 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
SPDX-License-Identifier: MIT

Licensed under the MIT License. See LICENSE in the repository root.
https://ayode.institute
-->

# This repository

Hartebeest plans a route and sequences its steps. It owns no model call, no
session, and no evidence: it consumes Klipspringer as a program through its CLI
and ready file, and it consumes Blesbok's provider and selection semantics
without re-implementing them.

## Layout

| Path | What lives there |
|---|---|
| `cmd/hartebeest` | the command surface: plan, run, resume, status, catalog, machine |
| `internal/planner` | route planning and the planner's contract |
| `internal/preflight` | top-level pre-planning worktree preparation, P1–P10 and frozen records |
| `internal/execution` | step execution, journal, repin, attribution |
| `internal/route` | the state machine and its validation |
| `internal/registry`, `internal/storage` | run registry and the storage tree |
| `internal/{packet,reply,request,router}` | instruction packets, replies, requests |
| `internal/{config,configref,runtimeconfig,registrylink,klipspringer}` | configuration and program boundaries |
| `materialize/` | the instruction-tree builder |
| `utilities/puku-mcp/` | the worktree-launchable puku HTTP MCP wrapper |
| `prepare-worktree.sh` | per-worktree puku index and provider preparation |
| `examples/` | an illustrative role tree, machine, and configuration |

## Commands

| Command | What it proves |
|---|---|
| `make check` | `gofmt`, `go vet`, the suite, the catalog and machine are current, installer syntax |
| `make race` | the complete Go suite under the race detector |
| `make build` | the binary builds, stamped with the version |
| `make catalog-check` | the committed catalog matches the role tree |
| `make machine-check` | the shipped machine is a valid machine |
| `make test-install` | the installer contract |
| `./prepare-worktree.sh [--check]` | build or refresh this worktree's puku index and report provider readiness; `--check` verifies without building |

`hartebeest plan` also runs `internal/preflight` before the planner launch. It
validates optional top-level scripts, locks the worktree preparation, verifies
tracked-clean config or provenance, prepares and checks puku/provider/MCP and
`events.log`, and freezes the record before constructing the planner envelope.
The shell script remains the direct manual preparation/check path; it does not
replace launch-path preflight.

## Environment

Go 1.27.4. Tests use no paid inference and no network; a test that needs an agent
session constructs a loopback fixture.

## Invariants that must hold

- One agent, one role definition: a special agent reads the whole catalog; an
  ordinary agent reads exactly one packet, its own. Never widen that split.
- Every role carries a contract: one mission in `role.md`, plus
  `preconditions.md`, `postconditions.md` and `invariants.md`. The packet
  declares the triple or none of it.
- History, advice and guidance are three separate products and three separate
  roles. A role that both records and recommends has lost its evidence.
- The catalog is derived: rebuild it when a role changes. A failing
  `catalog-check` is the check working.
- The `agents` object stays byte-identical to Blesbok's schema; Hartebeest's own
  nodes are removed by the launch projection.
- Add no workflow knowledge here: role names, skill paths and phases arrive
  through the configuration and the machine.
- Keep every refusal in `docs/design.md` implemented and tested, with its rule
  number and test name in agreement.
- Treat the route-planner's reply as untrusted data: strict decode, bounded size,
  validated against the machine, never interpolated into shell text.
- Top-level preparation is a harness launch-path lifecycle, not a role hook.
  Special agents run no role hooks, and ordinary #115 role hooks are unchanged.
- `PUKU_HOME` is pinned by preparation unless the operator supplied it; neither
  top-level nor role environment deltas may move it, and operator policy wins.
- Preparation's frozen output is a bounded `planning.json` summary plus one
  complete, authenticated run-input record. The latest record and append-only
  attempt log are not alternate execution inputs.

## Code search

`.puku.json` configures the curated documentation and source paths used by
puku's semantic and hybrid search. A fresh worktree has no puku index. The
planner launch path runs top-level preparation before code retrieval or MCP
startup; for manual work, run `./prepare-worktree.sh` before the first step to
build or refresh the per-worktree index and report provider readiness, and
`./prepare-worktree.sh --check` to verify it without building. Use
`puku query callers|affected|symbol|references|explain` for code-graph questions and `puku query lexical|exact|semantic|hybrid` for text
evidence. Puku is a static index: verify cited files and never treat an
unavailable or stale index as coverage.

`.agents/agents.json` declares the `puku` MCP server and permits it for `planner`,
`plan-reviewer`, `implementer` and `reviewer` through object-form entries
(`{"server": "puku", "allowedTools": ["*"]}`); a step names `puku` in its `mcp`
list. The `utilities/puku-mcp` wrapper execs the installed puku from `PATH` or
`PUKU_BIN`, pinned to the worktree root, and Klipspringer appends `--listen`.
The wrapper must be committed because Klipspringer refuses a server path with
uncommitted changes. This repository has no stack-graph provider: preparation
reports it unavailable and `puku provider status --json` reports no providers.

## Out of scope

Hardcoding one repository's process, and any provider or selection semantics that
belong to Blesbok.
