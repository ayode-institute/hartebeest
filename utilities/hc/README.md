# hc — the `.agents` compiler

`hc` turns a repository's `.agents/` workflow into the configuration Hartebeest
consumes. It has two commands: `validate` reads the source files, and
`compile` writes the Hartebeest-owned files into a separate output directory.
The source tree is never modified.

## Source layout

```text
.agents/
├── agents.json          providers and agents (a Klipspringer agents.json)
├── machine.json         the state machine the repository walks
├── repository.md        this repository's layout, commands and prerequisites
├── workflow.md          the normative description of the five steps
└── roles/
    └── <agent>/
        ├── role.md
        ├── preconditions.md
        ├── postconditions.md
        ├── invariants.md
        ├── environment.sh   optional, sourced before init and launch
        ├── init.sh          optional, run immediately before launch
        └── de-init.sh       optional, run after instance shutdown
```

Every agent in `agents.json` needs a matching role directory. The repository
must declare a `route-planner` agent and role: the route planner belongs to the
repository, not to the caller. Each role's `role.md` must declare exactly one
`**Mission:**` line; the catalog is derived from it. The three lifecycle scripts
are independently optional. `validate` and `compile` require regular,
non-symlink, readable files and valid `bash -n` syntax; init and de-init must
also have an executable source bit. Compilation writes each lifecycle script
`0755` and includes its SHA-256 in the packet manifest. Other packet files keep
`0644`. No role is required to adopt any script.

The machine declares `closed` as its terminal state and `disposition` as its
holding state. `merged` is a step, never a terminal. Every state's agents must
be defined in `agents.json`.

## Commands

```sh
# Validate the source files under ./.agents.
go run ./utilities/hc validate --root .

# Write the compiled configuration to ./.build/hc.
go run ./utilities/hc compile --root .

# Compile another repository, and replace a previous output.
go run ./utilities/hc compile --root ~/projects/oribi --output /tmp/hc-oribi --force

# Write only the Blesbok projection, for the model-validation report.
go run ./utilities/hc create-projection --root . --output projection.json
```

`create-projection` builds the same compiled configuration in a private
temporary tree, loads it with Hartebeest's readers, and writes only the
Blesbok-safe projection (`providers` and `agents`). It does not write
`provenance.json`. Without `--output` it writes the projection to standard
output. This is the input to the separate, live model-validation report; `hc`
does not call a provider.

`compile` writes:

```text
<output>/
├── agents.json       the full Hartebeest configuration
├── machine.json      the validated machine
├── catalog.json      the capability catalog derived from roles/
├── projection.json   the Blesbok-safe view (providers and agents only)
├── provenance.json   source and compiled-output SHA-256 manifest
├── context/          repository.md and workflow.md, copied for the route record
├── board/            the project-owned board feature, when .agents/board exists
└── packets/
    └── <agent>/      role.md, the contract triple, supporting files, manifest.json
```

`provenance.json` is written into the staging tree before it replaces the
output. Its deterministic, indented JSON fields are:

- `version`: the manifest format version, currently `1`;
- `kind`: `hc.compile`, identifying the producer;
- `sources`: every regular file below `.agents/`, sorted by worktree-relative
  slash-separated `path`, with its lowercase SHA-256 in `sha256`;
- `outputs`: every compiled file except `provenance.json` itself, sorted by
  output-relative slash-separated `path`, with its SHA-256 in `sha256`.

Route preparation uses the manifest to verify that a generated route
configuration still matches both the recorded source files and its compiled
output bytes. This establishes provenance even when the generated configuration
is not tracked by Git, without requiring preparation to rewrite the config.

The optional `board/` directory carries the four project-owned files:

```text
.agents/board/
├── transition-map.json       enabled flag, project, edge -> status map, stops
├── transition-handlers.json  the Nyala handler declaration for this project
├── transition-adaptor.py     applies one transition to the project board
└── enqueue-transition.sh     the route hook; enqueues a Nyala job when enabled
```

`hc validate` checks the board files when the directory is present: the map must
reference only machine-declared edges, a status must be a project option, every
non-terminal machine edge must have a rule, the handler program must exist, and
the two scripts must be executable. An absent `board/` is the normal disabled
state. `enabled: false` keeps the hook a no-op; enabling the board is a
per-project decision. The host must still pass `enqueue-transition.sh` as the
route hook and compose the project's `transition-handlers.json` into the Nyala
registry; the files alone do not register a worker.

The compiled `agents.json` adds the three Hartebeest-owned nodes the source
does not author:

- `special-agents.route-planner` names the repository's `route-planner`;
- `instructions.<agent>.packet` points at `packets/<agent>`;
- `capabilities.catalog` points at `catalog.json`.

`compile` loads the result with the same configuration, packet, catalog and
machine readers Hartebeest uses before it replaces any output. It rejects a
non-empty output directory unless `--force` is passed, refuses to write inside
`.agents/`, and refuses an output that is the repository root or one of its
ancestors.

## What this is not

`hc` does not run a model, generate the Blesbok model-validation report, plan a
route, or execute a step. The report is a separate, live-credential check of
the compiled projection; see the Hartebeest report utility. A route is planned
against `<output>/machine.json` and `<output>/agents.json`.
