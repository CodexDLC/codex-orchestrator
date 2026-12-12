#!/bin/sh
set -eu

usage() {
    echo 'Usage: sh install.sh [OWNER/REPO] [--tag TAG] [--codex-home PATH]' >&2
    exit 2
}

repository='CodexDLC/codex-orchestrator'
if [ "$#" -ge 1 ]; then
    case "$1" in
        -*) ;;
        *) repository=$1; shift ;;
    esac
fi
case "$repository" in
    */*) owner=${repository%%/*}; repo=${repository#*/} ;;
    *) usage ;;
esac
case "$owner" in ''|*[!A-Za-z0-9-]*|-*|*-) usage ;; esac
case "$repo" in ''|.|..|*[!A-Za-z0-9._-]*) usage ;; esac
tag=
codex_home=
while [ "$#" -gt 0 ]; do
    case "$1" in
        --tag) [ "$#" -ge 2 ] || usage; tag=$2; [ -n "$tag" ] || usage; shift 2 ;;
        --codex-home) [ "$#" -ge 2 ] || usage; codex_home=$2; [ -n "$codex_home" ] || usage; shift 2 ;;
        *) usage ;;
    esac
done

case "$(uname -s)" in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) echo 'Unsupported operating system' >&2; exit 1 ;;
esac
case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) echo 'Unsupported architecture' >&2; exit 1 ;;
esac

if [ -z "$tag" ]; then
    latest=$(curl -fsSL -o /dev/null -w '%{url_effective}' "https://github.com/$repository/releases/latest")
    case "$latest" in
        "https://github.com/$repository/releases/tag/"*) tag=${latest##*/} ;;
        *) echo 'Could not resolve the latest stable release' >&2; exit 1 ;;
    esac
fi
case "$tag" in v*[!A-Za-z0-9._-]*|v|'') echo 'Invalid release tag' >&2; exit 1 ;; v*) ;; *) echo 'Invalid release tag' >&2; exit 1 ;; esac

archive="codex-orch-$os-$arch.tar.gz"
temp_dir=$(mktemp -d "${TMPDIR:-/tmp}/codex-orch.XXXXXXXX")
trap 'rm -rf -- "$temp_dir"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
base_url="https://github.com/$repository/releases/download/$tag"
curl -fsSL -o "$temp_dir/SHA256SUMS" "$base_url/SHA256SUMS"
curl -fsSL -o "$temp_dir/$archive" "$base_url/$archive"

checksum=$(awk -v name="$archive" '
    $2 == name { count++; if (length($1) == 64 && $1 ~ /^[0-9a-fA-F]+$/ && NF == 2) value=tolower($1); else bad=1 }
    END { if (count != 1 || bad) exit 1; print value }
' "$temp_dir/SHA256SUMS") || { echo 'Missing, duplicate, or malformed archive checksum' >&2; exit 1; }
if [ "$os" = darwin ]; then
    actual=$(shasum -a 256 "$temp_dir/$archive")
else
    actual=$(sha256sum "$temp_dir/$archive")
fi
actual=${actual%% *}
[ "$actual" = "$checksum" ] || { echo 'Archive checksum mismatch' >&2; exit 1; }
tar -xzf "$temp_dir/$archive" -C "$temp_dir" codex-orch
chmod +x "$temp_dir/codex-orch"
if [ -n "$codex_home" ]; then
    "$temp_dir/codex-orch" install --yes --codex-home "$codex_home"
else
    "$temp_dir/codex-orch" install --yes
fi
