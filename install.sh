#!/usr/bin/env bash
# © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
# SPDX-License-Identifier: MIT
#
# Licensed under the MIT License. See LICENSE in the repository root.
# https://ayode.institute

set -euo pipefail
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
prefix=${KLIP_INSTALL_ROOT:-$HOME/.local}

# go.mod is the single source of the minimum Go version; a second copy here would
# be a number that drifts silently.
required_go=$(sed -n 's/^go[[:space:]]\{1,\}\([0-9][0-9.]*\).*/\1/p' "$root/go.mod")
[[ -n $required_go ]] || { echo 'go.mod declares no Go version.' >&2; exit 1; }

# go_at_least REQUIRED — succeed when the local toolchain is not older. Everything
# is an if-condition, so a false comparison can never trip `set -e`.
go_at_least() {
    local have major minor patch rmajor rminor rpatch status=1
    have=$(GOTOOLCHAIN=local go env GOVERSION 2>/dev/null) || return 1
    have=${have#go}
    IFS=. read -r major minor patch <<< "$have"
    IFS=. read -r rmajor rminor rpatch <<< "$1"
    major=${major:-0} minor=${minor:-0} patch=${patch:-0}
    rmajor=${rmajor:-0} rminor=${rminor:-0} rpatch=${rpatch:-0}
    if   (( major > rmajor )); then status=0
    elif (( major < rmajor )); then status=1
    elif (( minor > rminor )); then status=0
    elif (( minor < rminor )); then status=1
    elif (( patch >= rpatch )); then status=0
    fi
    return $status
}

check() {
    [[ $(uname -s) == Linux ]]
    command -v git >/dev/null
    command -v go >/dev/null || { echo "Go ${required_go} or newer is required." >&2; return 1; }
    go_at_least "$required_go" || { echo "Go ${required_go} or newer is required." >&2; return 1; }
    test -r "$root/LICENSE" || { echo 'LICENSE is missing.' >&2; return 1; }
    if [[ -x $prefix/bin/hartebeest ]]; then
        "$prefix/bin/hartebeest" version >/dev/null
    fi
}

case "${1:-}" in
    --dry-run)
        cat <<PLAN
Require Linux, Git and Go ${required_go} or newer.
Run the repository tests and vet, then build the Go CLI.
Install the native binary and MIT license into ${prefix}.
Set KLIP_INSTALL_ROOT to choose the destination prefix (default ~/.local).
No agent session, model inference, push or repository publication is performed.
PLAN
        exit 0 ;;
    --check)
        check
        echo "Installation prerequisites are available for ${prefix}."
        exit 0 ;;
    -h|--help)
        printf 'Usage: ./install.sh [--dry-run|--check]\n'
        exit 0 ;;
    '') ;;
    *) printf 'Unknown option: %s\nUsage: ./install.sh [--dry-run|--check]\n' "$1" >&2; exit 2 ;;
esac

[[ $(uname -s) == Linux ]] || { echo 'Linux is required.' >&2; exit 1; }
command -v git >/dev/null || { echo 'Install Git first.' >&2; exit 1; }
command -v go >/dev/null || { echo "Install Go ${required_go} or newer first." >&2; exit 1; }
go_at_least "$required_go" || { echo "Go ${required_go} or newer is required." >&2; exit 1; }
[[ -r $root/LICENSE ]] || { echo 'LICENSE is missing.' >&2; exit 1; }

work=$(mktemp -d)
install_pending=
trap 'rm -rf -- "$work"; [[ -n $install_pending ]] && rm -f -- "$install_pending"' EXIT

# The binary reports the tag it was built from, so a release is identifiable from
# the executable alone. An untagged build keeps the source default.
revision=$(git -C "$root" describe --tags --always --dirty 2>/dev/null || true)
revision=${revision#v}
[[ -n $revision ]] || revision=0.1.0-dev

(cd -- "$root" && go test -count=1 ./... && go vet ./...)
go build -trimpath -ldflags "-X main.version=$revision" -o "$work/hartebeest" "$root/cmd/hartebeest"
"$work/hartebeest" version

app="$prefix/share/hartebeest"
mkdir -p "$prefix/bin" "$app"
install -m 0644 "$root/LICENSE" "$app/LICENSE"
# Materialize beside the destination and rename only after the full build succeeds.
install_pending=$(mktemp "$prefix/bin/.hartebeest.XXXXXXXX")
install -m 0755 "$work/hartebeest" "$install_pending"
mv -f -- "$install_pending" "$prefix/bin/hartebeest"
install_pending=
printf 'Installed Go hartebeest %s in %s/bin.\n' "$revision" "$prefix"
printf 'Licenses are installed under %s.\n' "$app"
