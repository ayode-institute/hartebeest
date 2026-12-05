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
mkdir -p "$work/path" "$work/oldpath"
# Explicit command inventory: install.sh sees these and nothing else, so a new
# dependency on an ambient command fails here instead of on an operator's host.
for command in bash sh dirname cat uname git go mktemp rm mkdir cp chmod mv install sed; do
    ln -s "$(command -v "$command")" "$work/path/$command"
done
cp -a "$work/path/." "$work/oldpath/"
rm "$work/oldpath/go"
cat > "$work/oldpath/go" <<'MOCK'
#!/usr/bin/env bash
printf 'go1.0.0\n'
MOCK
chmod 755 "$work/oldpath/go"

export KLIP_INSTALL_ROOT="$work/prefix"
export PATH="$work/path"
export CGO_ENABLED=0
unset GOWORK GOFLAGS

bash "$root/install.sh" --dry-run
[[ ! -e "$KLIP_INSTALL_ROOT" ]]
bash "$root/install.sh" --check
# An older Go is refused before anything is built or installed.
if PATH="$work/oldpath" bash "$root/install.sh" 2>/dev/null; then
    printf 'A toolchain older than go.mod was accepted\n' >&2
    exit 1
fi
[[ ! -e "$KLIP_INSTALL_ROOT" ]]

bash "$root/install.sh"
[[ -x "$KLIP_INSTALL_ROOT/bin/hartebeest" ]]
[[ -s "$KLIP_INSTALL_ROOT/share/hartebeest/LICENSE" ]]
expected=$(cd -- "$root" && git describe --tags --always --dirty | sed 's/^v//')
[[ $("$KLIP_INSTALL_ROOT/bin/hartebeest" version) == "hartebeest $expected" ]]
# The binary is materialized beside the destination and renamed, never left behind.
shopt -s nullglob
leftover=("$KLIP_INSTALL_ROOT"/bin/.hartebeest.*)
shopt -u nullglob
[[ ${#leftover[@]} -eq 0 ]]
printf 'PASS disposable install, prefix confinement, tag stamping and toolchain refusal\n'
