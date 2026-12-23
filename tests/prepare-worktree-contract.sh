#!/usr/bin/env bash
# © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
# SPDX-License-Identifier: MIT
#
# Licensed under the MIT License. See LICENSE in the repository root.
# https://ayode.institute

set -euo pipefail
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
repo="$work/repo"
state="$work/state"
system="$work/system"
bin="$work/bin"
mkdir -p "$repo" "$state" "$system" "$bin"
cp "$root/prepare-worktree.sh" "$repo/prepare-worktree.sh"
chmod 755 "$repo/prepare-worktree.sh"

bash_bin=$(command -v bash)
for command in dirname grep sed mkdir chmod touch cat rm; do
    ln -s "$(command -v "$command")" "$system/$command"
done
ln -s "$bash_bin" "$system/bash"
cat > "$bin/puku" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "$FAKE_PUKU_LOG"
case "$*" in
    "index status --json")
        if [[ -f "$FAKE_PUKU_STATE/index" ]]; then
            printf '{\n  "root": "%s",\n  "index_path": "%s/index.json",\n  "exists": true,\n  "current_commit": "test"\n}\n' "$FAKE_PUKU_STATE" "$FAKE_PUKU_STATE"
        else
            printf '{\n  "root": "%s",\n  "index_path": "%s/index.json",\n  "exists": false,\n  "current_commit": "test"\n}\n' "$FAKE_PUKU_STATE" "$FAKE_PUKU_STATE"
        fi
        ;;
    "index build")
        touch "$FAKE_PUKU_STATE/index"
        printf 'fake index built\n'
        ;;
    "index refresh")
        [[ -f "$FAKE_PUKU_STATE/index" ]]
        printf 'fake index refreshed\n'
        ;;
    *)
        printf 'unexpected fake puku arguments: %s\n' "$*" >&2
        exit 2
        ;;
esac
FAKE
chmod 755 "$bin/puku"
export FAKE_PUKU_STATE="$state"
export FAKE_PUKU_LOG="$work/puku.log"
export PATH="$bin:$system"
: > "$FAKE_PUKU_LOG"

output=$(cd "$repo" && ./prepare-worktree.sh)
grep -Fx 'index build' "$FAKE_PUKU_LOG" >/dev/null
[[ -f "$state/index" ]]
grep -F 'fake index built' <<< "$output" >/dev/null
grep -Fx 'stack-graph provider: unavailable (tools/stack-graph/make.sh is absent in this repository; puku provider status reports no providers)' <<< "$output" >/dev/null
printf 'PASS fresh preparation builds the puku index and reports stack-graph unavailable\n'

: > "$FAKE_PUKU_LOG"
output=$(cd "$repo" && ./prepare-worktree.sh)
grep -Fx 'index refresh' "$FAKE_PUKU_LOG" >/dev/null
grep -F 'fake index refreshed' <<< "$output" >/dev/null
printf 'PASS subsequent preparation refreshes the puku index\n'

(cd "$repo" && ./prepare-worktree.sh --check >/dev/null)
rm "$state/index"
if output=$(cd "$repo" && ./prepare-worktree.sh --check 2>&1); then
    printf 'a missing puku index passed --check\n' >&2
    exit 1
fi
grep -F 'ERROR: puku index is missing for' <<< "$output" >/dev/null
printf 'PASS --check verifies the puku index\n'

touch "$state/index"
mkdir -p "$repo/tools/stack-graph"
cat > "$repo/tools/stack-graph/make.sh" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
mkdir -p ../../.build
printf '#!/usr/bin/env bash\n' > ../../.build/stack-graph
chmod 755 ../../.build/stack-graph
FAKE
chmod 755 "$repo/tools/stack-graph/make.sh"
output=$(cd "$repo" && ./prepare-worktree.sh)
grep -F 'stack-graph provider: ready (' <<< "$output" >/dev/null
[[ -x "$repo/.build/stack-graph" ]]
printf 'PASS declared stack-graph tooling is built and verified\n'

if output=$(cd "$repo" && PATH="$system" "$bash_bin" ./prepare-worktree.sh 2>&1); then
    printf 'preparation succeeded without puku\n' >&2
    exit 1
fi
grep -F 'ERROR: puku not found on PATH; install the Eland-pinned puku or set PUKU_BIN' <<< "$output" >/dev/null
printf 'PASS missing puku is reported clearly\n'
