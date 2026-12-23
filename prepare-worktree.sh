#!/usr/bin/env bash
# © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
# SPDX-License-Identifier: MIT
#
# Licensed under the MIT License. See LICENSE in the repository root.
# https://ayode.institute

set -euo pipefail
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
cd "$root"

usage() {
    printf 'usage: ./prepare-worktree.sh [--check]\n'
}

check=false
case "${1:-}" in
    "") ;;
    --check) check=true ;;
    --help|-h)
        usage
        exit 0
        ;;
    *)
        usage >&2
        exit 2
        ;;
esac
if (( $# > 1 )); then
    usage >&2
    exit 2
fi

puku=${PUKU_BIN:-}
if [[ -z "$puku" ]]; then
    puku=$(command -v puku || true)
fi
if [[ -z "$puku" ]]; then
    printf 'ERROR: puku not found on PATH; install the Eland-pinned puku or set PUKU_BIN\n' >&2
    exit 1
fi

index_exists() {
    grep -Eq '"exists"[[:space:]]*:[[:space:]]*true' <<< "$1"
}

status=$("$puku" index status --json)
if index_exists "$status"; then
    printf 'puku index: present\n'
    if ! $check; then
        "$puku" index refresh
    fi
elif $check; then
    printf 'ERROR: puku index is missing for %s; run ./prepare-worktree.sh\n' "$root" >&2
    exit 1
else
    "$puku" index build
fi

status=$("$puku" index status --json)
if ! index_exists "$status"; then
    printf 'ERROR: puku index is missing for %s after preparation\n' "$root" >&2
    exit 1
fi
index_path=$(sed -n 's/.*"index_path"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' <<< "$status")

stack_state=unavailable
stack_tool=tools/stack-graph/make.sh
stack_local=tools/stack-graph/.build/stack-graph
stack_root=.build/stack-graph
if [[ -f "$stack_tool" ]]; then
    if ! $check; then
        (cd tools/stack-graph && ./make.sh)
    fi
    stack_binary=
    if [[ -x "$stack_local" ]]; then
        stack_binary=$stack_local
    elif [[ -x "$stack_root" ]]; then
        stack_binary=$stack_root
    fi
    if [[ -z "$stack_binary" ]]; then
        if $check; then
            printf 'ERROR: stack-graph provider binary is missing; run ./prepare-worktree.sh\n' >&2
        else
            printf 'ERROR: stack-graph provider build produced no executable at %s or %s\n' "$stack_local" "$stack_root" >&2
        fi
        exit 1
    fi
    stack_state=ready
    printf 'stack-graph provider: ready (%s)\n' "$stack_binary"
else
    printf 'stack-graph provider: unavailable (tools/stack-graph/make.sh is absent in this repository; puku provider status reports no providers)\n'
fi
printf 'worktree ready: puku index %s; stack-graph %s\n' "$index_path" "$stack_state"
