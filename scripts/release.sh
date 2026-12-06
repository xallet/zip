#!/usr/bin/env bash
# Builds the release assets of one adapter: a sealed ext package archive for each
# target and the index.json that lists them, ready to attach to a GitHub release.
# Users add the index with
#   ext source add NAME https://github.com/OWNER/REPO/releases/download/ADAPTER-vVERSION/index.json
#
# Usage: scripts/release.sh ADAPTER VERSION OUTDIR
#   ADAPTER  an adapter directory of this repository (holding ext.json)
#   VERSION  X.Y.Z, used in the archive names
#   OUTDIR   a directory that must not exist yet
# Environment: EXT names the ext executable (default: ext on PATH; 0.2.0 or later).
set -euo pipefail

die() { echo "release: $*" >&2; exit 1; }
[ $# -eq 3 ] || die "usage: scripts/release.sh ADAPTER VERSION OUTDIR"
adapter=$1 version=$2 out=$3
ext=${EXT:-ext}
[[ $adapter =~ ^[a-z0-9_]+$ ]] || die "adapter name $adapter is not a package name"
[[ $version =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] || die "version $version is not X.Y.Z"
root=$(cd "$(dirname "$0")/.." && pwd)
[ -f "$root/$adapter/ext.json" ] || die "no adapter $adapter in $root"
[ ! -e "$out" ] || die "$out already exists"

# Pack from an isolated copy, so nothing else in the checkout can reach the package.
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp -R "$root/$adapter" "$work/$adapter"
mkdir -p "$out"
for target in darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do
  os=${target%/*} arch=${target#*/}
  "$ext" package pack "$work/$adapter" --output "$out/$adapter-$version-$os-$arch.zip" --os "$os" --arch "$arch" >/dev/null
done
"$ext" package index "$out/index.json" "$out"/*.zip >/dev/null
ls "$out"
