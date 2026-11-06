#!/bin/sh
# Build a new, standalone Agent release from a clean, explicit Git commit.
set -eu
umask 077
[ "$#" -eq 2 ] || { echo 'usage: build-release.sh /absolute/new/release COMMIT' >&2; exit 2; }
out=$1
case "$out" in /*) ;; *) echo 'absolute output required' >&2; exit 2;; esac
[ ! -e "$out" ] && [ ! -L "$out" ] || { echo 'output already exists' >&2; exit 2; }
repo=$(CDPATH='' cd -- "$(dirname "$0")/../.." && pwd)
[ -z "$(git -C "$repo" status --porcelain --untracked-files=all)" ] || {
 echo 'source checkout must be clean (including untracked files); commit changes first' >&2; exit 2;
}
sha=$(git -C "$repo" rev-parse --verify --end-of-options "$2^{commit}")
node=${ATRIUM_RELEASE_NODE:-$(command -v node)}
case "$node" in /*) ;; *) echo 'absolute Node executable required' >&2; exit 2;; esac
[ -x "$node" ] || { echo 'Node executable unavailable' >&2; exit 2; }
PATH="$(dirname "$node"):$PATH"
export PATH
npm=$(command -v npm)
go=$(command -v go)
python=$(command -v python3)
npm_cache=${ATRIUM_RELEASE_NPM_CACHE:-${HOME:?HOME required}/.npm}
go_cache=$(go env GOCACHE)
go_modules=$(go env GOMODCACHE)
work=$(mktemp -d "${TMPDIR:-/tmp}/atrium-agent-release.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM
mkdir "$work/source" "$work/home" "$work/tmp"
: > "$work/npm-user.conf"
: > "$work/npm-global.conf"
# Separate archive creation/extraction: a failed git archive must never be hidden by a pipe.
git -C "$repo" archive --format=tar --output="$work/source.tar" "$sha"
# A committed symlink can point outside the archive (including host credentials).
# Reject links before extraction or executing any archived helper/build script.
"$python" - "$work/source.tar" <<'PYARCHIVE'
import pathlib, sys, tarfile
with tarfile.open(sys.argv[1]) as archive:
    for entry in archive:
        path = pathlib.PurePosixPath(entry.name)
        if entry.issym() or entry.islnk() or path.is_absolute() or '..' in path.parts or not (entry.isfile() or entry.isdir()):
            raise SystemExit('release archive must contain only confined regular files/directories')
PYARCHIVE
tar -xf "$work/source.tar" -C "$work/source"
source="$work/source"
# Run only the helper committed in the selected source, never dirty working files.
[ -f "$source/deploy/agent/release-files.py" ] || { echo 'commit has no Agent release support' >&2; exit 2; }
mkdir "$out"
printf '%s\n' "$sha" > "$out/.atrium-agent-release-incomplete"
"$python" "$source/deploy/agent/release-files.py" copy "$source" "$out"
cd "$source"
env -i HOME="$work/home" TMPDIR="$work/tmp" PATH="$PATH" GOCACHE="$go_cache" GOMODCACHE="$go_modules" CGO_ENABLED=0 \
 "$go" build -mod=readonly -trimpath -buildvcs=false -ldflags "-X github.com/DituLin/Atrium/internal/version.Commit=$sha -X github.com/DituLin/Atrium/internal/version.Version=$sha" \
 -o "$out/bin/atrium-agent" ./cmd/atrium-agent
case "${ATRIUM_RELEASE_NATIVE:-0}" in
 0) ;;
 1)
  [ "$(uname -s)/$(uname -m)" = Darwin/arm64 ] || { echo 'native archive parser requires Darwin arm64' >&2; exit 2; }
  env -i HOME="$work/home" TMPDIR="$work/tmp" PATH="$PATH" \
   sh "$source/adapters/macos-archive-parser/build.sh" "$out/tools/archive-parser/helper"
  ;;
 *) echo 'ATRIUM_RELEASE_NATIVE must be 0 or 1' >&2; exit 2;;
esac
cd "$out/adapters/agent"
env -i HOME="$work/home" TMPDIR="$work/tmp" PATH="$PATH" npm_config_cache="$npm_cache" \
 npm_config_userconfig="$work/npm-user.conf" npm_config_globalconfig="$work/npm-global.conf" npm_config_engine_strict=true PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 \
 "$npm" ci --ignore-scripts --include=optional --no-audit --no-fund
# Verify byte identity of the lock after npm; an install may not rewrite committed pins.
cmp "$source/adapters/agent/package-lock.json" "$out/adapters/agent/package-lock.json"
env -i HOME="$work/home" TMPDIR="$work/tmp" PATH="$PATH" \
 "$node" "$out/deploy/agent/verify-dependencies.mjs" "$out/adapters/agent" > "$out/dependency-verification.json"
"$python" "$source/deploy/agent/release-files.py" manifest "$out" "$sha" "$node" "$npm" "$go"
rm "$out/.atrium-agent-release-incomplete"
printf 'Built Agent commit %s at %s. No service was started; configure private paths separately.\n' "$sha" "$out"
