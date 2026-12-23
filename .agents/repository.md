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
| `internal/execution` | step execution, journal, repin, attribution |
| `internal/route` | the state machine and its validation |
| `internal/registry`, `internal/storage` | run registry and the storage tree |
| `internal/{packet,reply,request,router}` | instruction packets, replies, requests |
| `internal/{config,configref,runtimeconfig,registrylink,klipspringer}` | configuration and program boundaries |
| `materialize/` | the instruction-tree builder |
| `examples/` | an illustrative role tree, machine, and configuration |

## Commands

| Command | What it proves |
|---|---|
| `make check` | `gofmt`, `go vet`, the suite, the catalog and machine are current, installer syntax |
| `make build` | the binary builds, stamped with the version |
| `make catalog-check` | the committed catalog matches the role tree |
| `make machine-check` | the shipped machine is a valid machine |
| `make test-install` | the installer contract |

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

## Code search

`.puku.json` configures the curated documentation and source paths used by
puku's semantic and hybrid search. When puku is available, use
`puku query callers|affected|symbol|references|explain` for code-graph
questions and `puku query lexical|exact|semantic|hybrid` for text evidence; the
index must exist (`puku index build` or `puku index refresh`). Puku is a static
index: verify cited files and never treat an unavailable or stale index as
coverage.

## Out of scope

Hardcoding one repository's process, and any provider or selection semantics that
belong to Blesbok.
