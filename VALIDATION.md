<!--
© 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
SPDX-License-Identifier: MIT

Licensed under the MIT License. See LICENSE in the repository root.
https://ayode.institute
-->

# Validation

These are measured results from the seed revision, not a claim about route
planning, which is not implemented. Re-run them rather than trusting this file.

Environment: Go 1.27.4 on linux/amd64, 2026-12-03.

```sh
make check
```

| Check | Command | Result |
| --- | --- | --- |
| Formatting | `gofmt -l cmd internal` | no files reported |
| Vet | `go vet ./...` | clean |
| Tests | `go test -count=1 ./...` | **63 tests pass**, 0 fail (config 26, packet 10, catalog 10, materialize 6, machine 5, route 4, main 2); 38 refusal sub-arms drive the machine and route rules |
| Build | `go build ./...` and `make build` | `bin/hartebeest` produced, stamped with the Git tag |
| Installer | `./install.sh --dry-run`, `./install.sh --check`, `./install.sh` | binary and LICENSE installed under a disposable `KLIP_INSTALL_ROOT`; `hartebeest version` reports the Git tag |
| Installer contract | `make test-install` | PASS disposable install, prefix confinement, tag stamping and toolchain refusal |
| Instruction roots | `bin/hartebeest materialize --role <role> --packet <repo>/agents/<role> --pool <repo>/docs/instructions --root <tmp>/<role>` | nine of nine role trees built; every root's instruction links resolve inside it |
| Catalog freshness | `make catalog-check` | committed `examples/catalog.json` matches a rebuild from `examples/roles` |
| Machine validity | `go run ./cmd/hartebeest machine validate --machine examples/machine.json` | `valid machine example-delivery v1`, 4 states, digest printed; `make machine-check` runs it in `make check` |
| Route validation | `go run ./cmd/hartebeest route validate --machine … --route …` | a legal walk is accepted with its step list; every rule R1–R9 has a refusal arm naming the rule and the offending step |
| Configuration accepted | `bin/hartebeest validate --config examples/agents.json` | `valid`; 3 agents, 3 packets, catalog with 3 agents |

## Instruction roots over a real repository

`materialize` was run over the nine role trees this project exists to serve —
`agents/<role>` with `--pool docs/instructions`, one root each:

| Revision | Roots built | What was refused |
| --- | --- | --- |
| before the citation fix | 1 of 9 | links to documents the dependency inventory classifies as informational, and citations of scripts it does not ship |
| after the citation fix | **9 of 9** | none |

A root that builds is self-contained by construction: `verify` walks every
materialized Markdown file and refuses a link that resolves to a missing
document or outside the root.

## Refusals exercised end to end

Each of these was run against a copy of `examples/`, not only in a unit test.

```text
$ bin/hartebeest validate --config examples/agents.json      # orchestrator's entry
                                                             # pointed at the implementer's packet
hartebeest: examples/agents.json: configuration refused:
  instructions.orchestrator declares packet role "implementer";
  an agent may launch only its own role definition
```

```text
$ bin/hartebeest validate --config examples/agents.json      # a role.md edited
                                                             # after its packet was built
hartebeest: examples/agents.json: configuration refused: instructions.router:
  packet "/…/examples/roles/router": instruction packet refused:
  file "role.md": declared sha256 does not match the bytes on disk
```

The refusal tests cover: undefined special-agent name, absent or empty
`special-agents`, unknown special agent, special agent without `agent`, unknown
field inside a special agent, orphan and missing `instructions` entries,
instruction entry without a packet path, absent `capabilities`, unknown top-level
node, missing `providers`/`agents`, empty document, trailing document, exact-bytes
retention, packet role mismatch, packet path escaping or absolute, source-root
escape, hash mismatch, undeclared source, packet without `role.md`, unknown
manifest field, wrong manifest version, missing manifest, catalog missing or extra
agents, stale catalog digests, edited catalog role text, duplicate catalog agents,
a role tree with no roles, a role without a mission line, a role without its
contract triple, a partially declared contract in a packet, and a catalog whose
contract digests differ from the packet's, an unclassified Markdown link outside
the packet and the pool, and a reference asked to be materialized from outside
the pool — plus the committed example configuration. Lifecycle packet refusals
cover a declared script digest mismatch, a symlink resolving outside the packet,
invalid Bash syntax, a non-executable init or de-init, and a non-regular or
unreadable script. Compile/materialize tests verify all three optional scripts
retain `0755` and their manifest digests; absence remains a no-op.

The installer refuses a toolchain older than the version `go.mod` names, before
anything is built or written; `make test-install` proves that refusal together
with a disposable prefix and an isolated `PATH`.

## Route worktree preparation (#120)

Environment: Go 1.27.5 on linux/amd64, 2026-12-24. These measurements name the
code tree at base `3eee50eb91468b7e7f5299a46dca807ca9aef6d2` plus the preserved
change set after S1–S4 and before the S7 checkpoint commit. All test agents and
MCP fixtures are local fakes; no paid inference or external network is used.
This file is documentation, **not a gate input**: `make check` does not read it,
and the S7 command results at the committed tree are the authoritative record.

The regression test was copied unchanged onto a non-registering `git archive`
export of the approved base. The exact command was:

```sh
base=$(mktemp -d); git archive 3eee50eb91468b7e7f5299a46dca807ca9aef6d2 | tar -x -C "$base"; cp internal/planner/regression_base_test.go "$base/internal/planner/"; (cd "$base" && go test -count=1 -run '^TestPreparationFailureAbortsBeforeThePlannerLaunches$' ./internal/planner -v); status=$?; rm -rf "$base"; exit $status
```

The implementer re-ran it after S4: it exited **1** at
`regression_base_test.go:84`, because the base returned no `ErrPlanner` and
launched the planner instead of refusing the failing `init.sh`. The same test
passed in the preserved tree. The export was removed and `git worktree list`
was byte-for-byte unchanged; no second worktree or branch was registered.

After S4, `test -z "$(gofmt -l cmd internal utilities)"`, `go vet ./...`, and
`go build ./...` all exited 0. The exact S7 gates then exited 0 in this order:

1. `make check`: gofmt, `go vet ./...`, the full uncached suite, catalog, machine
   and repository workflow checks, installer syntax and all five preparation
   contract scenarios passed.
2. `make race`: `go test -race -count=1 ./...` passed for every package.
3. The S3 preflight selector passed all 20 named top-level tests. In particular,
   `TestMatchingConfigIsAccepted` passed its tracked-clean and provenance arms;
   `TestRepeatedPreparationIsIdempotent` passed its build/refresh, attempt,
   event and lock arms; both de-init tests passed.
4. The S3 planner selector passed all six named tests.
   `TestTopLevelEnvironmentReachesThePlannerLaunch` is in this planner selector;
   `TestChangedTopLevelScriptRefusesTheRun` is in the preflight selector.

`go test -count=1 ./internal/execution ./internal/lifecycle` also passed, keeping
the ordinary #115 lifecycle and special-agent boundaries green. The fake puku
was built only with an explicit `go build -o <temporary-directory>/fakepuku`; no
binary was written into the worktree.

The S6 structured JSON comparison found exactly one semantic difference:
`/providers/openrouter/models/kimi-k3.1-pro-high/context_window_tokens` changed
from `1000000` to `1048576`. Verification-only compilation with
`go run ./utilities/hc compile --root . --output <temporary-directory> --force`
reproduced `agents.json` SHA-256
`bff547e1f9ed9d98ae9cd636ce91707cf3d7958eead1419da8ca030f5326e385` and
`provenance.json` SHA-256
`b3c93eac831bdc3280695d39031e601d313f64a24e4ea229ff6ba43c9a98b316`.
`go run ./utilities/hc validate --root .` printed `valid` with 6 agents, 7 states
and terminals closed. Nothing was compiled into `.build/hc`.

### Every-output provenance verification (F-PROV-1)

At base `8e1172b14246304f92f4671ba91c0d6a4404d2fc`, the unchanged regression
file was copied onto a non-registering archive export with:

```sh
base=$(mktemp -d); git archive 8e1172b14246304f92f4671ba91c0d6a4404d2fc | tar -x -C "$base"; cp internal/preflight/config_output_test.go "$base/internal/preflight/"; (cd "$base" && go test -count=1 -run '^TestNonAgentsProvenanceOutputMismatchRefusesP3$' ./internal/preflight -v); status=$?; rm -rf "$base"; exit $status
```

It exited **1** with `error = <nil> (rule ""); want P3`: the old verifier
accepted the changed non-agents output. At the correction,
`go test -count=1 ./internal/preflight` exited 0, including the new regression,
the matching multi-output arm, and missing, mismatched and escaping-output
refusals.

`go run ./utilities/hc compile --root . --output <temporary-directory> --force`
wrote 40 output rows only to that temporary directory. `sha256sum` measured
`agents.json` as
`bff547e1f9ed9d98ae9cd636ce91707cf3d7958eead1419da8ca030f5326e385` and
`provenance.json` as
`a322cbab1e97a65fde1503bceeb88c43deca1db713392f06e04f838e1704848f`.
`go run ./utilities/hc validate --root .` exited 0 and printed `valid` with 6
agents, 7 states and terminals closed. The preserved `.build/hc` was neither
edited nor used as compiler output.

`./prepare-worktree.sh` exited 0 after building 232 files into 2461 graph nodes,
12668 edges, and 2422 document chunks and vectors. It reported stack-graph
unavailable because `tools/stack-graph/make.sh` is absent and puku reports no
providers. `./prepare-worktree.sh --check` also exited 0 and printed `puku index:
present` with the same provider state. A live loopback `puku mcp -worktree
<worktree> -no-autostart -listen 127.0.0.1:<port>` probe received HTTP 200 for
`POST /mcp` `initialize`; the JSON-RPC result named server `puku`, version
`0.1.0`, and the probe process group was terminated afterwards.

The P3 rule row names `TestMatchingConfigIsAccepted`. Beside the preparation
sequence, `TestRepeatedPreparationIsIdempotent` names the idempotency contract;
beside terminal de-init, `TestDeinitRunsOnceAtTerminal` names the resume-boundary
and marker-backed second-visit skip. No migration exists or is introduced.

## Seed revision's original non-goals

The seed measurements at the start of this file did not exercise any agent
launch, model call, route, state machine, or interaction with Klipspringer or
Blesbok. The #120 measurements above use local fakes for those boundaries; they
still make no paid model call.
