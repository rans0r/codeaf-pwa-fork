#!/usr/bin/env bash
# Put this fork's codeaf inside the WorkAF desktop app on a Mac.
# The app is a shell around a bundled codeaf sidecar; the fork only changes
# codeaf, so the shell and its other sidecars are kept and only codeaf is swapped.
set -euo pipefail
unset CDPATH

usage() {
  cat <<'USAGE'
Replace the codeaf sidecar inside WorkAF.app with a build of this checkout.

Usage:
  contrib/pwa/install-macos-app.sh [options]

Options:
  --app PATH     the app bundle, default /Applications/WorkAF.app
  --no-build     use the sidecar already in dist/app instead of building it
  --dry-run      print what would happen and change nothing
  --help         show this help

The build is `make app-sidecar` for this Mac's architecture. It needs Go 1.26:
the pinned garble does not build with 1.27. Homebrew's go@1.26 is used when
`go` is missing from PATH.

Replacing a file breaks the app's Developer ID signature, so the bundle is
re-signed ad hoc. macOS must let the terminal change other developers' apps:
System Settings, Privacy & Security, App Management. An update of the app
brings the upstream sidecar back; run this again afterwards.
USAGE
}

die() {
  printf 'install-macos-app.sh: %s\n' "$1" >&2
  exit 2
}

app=/Applications/WorkAF.app
build=1
dry=0
while [ $# -gt 0 ]; do
  case "$1" in
    --app)
      [ $# -ge 2 ] || die "--app needs a value"
      app=$2
      shift 2
      ;;
    --no-build) build=0; shift ;;
    --dry-run) dry=1; shift ;;
    --help | -h) usage; exit 0 ;;
    *) die "unknown argument: $1 (see --help)" ;;
  esac
done

[ "$(uname -s)" = Darwin ] || die "this is for macOS; on Linux see install.sh"
[ -x "$app/Contents/MacOS/codeaf" ] || die "no codeaf sidecar in $app"

case "$(uname -m)" in
  arm64) goarch=arm64 triple=aarch64-apple-darwin ;;
  x86_64) goarch=amd64 triple=x86_64-apple-darwin ;;
  *) die "no desktop target for $(uname -m)" ;;
esac

repo=$(cd "$(dirname "$0")/../.." && pwd)
sidecar="$repo/dist/app/codeaf-$triple"
# The Makefile names this public OAuth client ID; the app refuses a sidecar
# built without one, because it would offer no GitHub sign-in.
client_id=Ov23liZE8n5kPnDn5RcK

run() {
  if [ "$dry" = 1 ]; then
    printf '+ %s\n' "$*"
  else
    "$@"
  fi
}

if [ "$build" = 1 ]; then
  if ! command -v go >/dev/null 2>&1 && [ -x /opt/homebrew/opt/go@1.26/bin/go ]; then
    PATH=/opt/homebrew/opt/go@1.26/bin:$PATH
  fi
  command -v go >/dev/null 2>&1 || die "go is not installed (brew install go@1.26)"
  case "$(go env GOVERSION)" in
    go1.26*) ;;
    *) die "found $(go env GOVERSION); the sidecar build needs Go 1.26 (brew install go@1.26)" ;;
  esac
  run env GOTOOLCHAIN=local make -C "$repo" app-sidecar \
    APP_GOOS=darwin APP_GOARCH="$goarch" CODEAF_GITHUB_CLIENT_ID="$client_id"
fi

[ "$dry" = 1 ] || [ -x "$sidecar" ] || die "no sidecar at $sidecar; drop --no-build"

# Overwriting the executable of a running process can crash it.
if pgrep -f "$app/Contents/MacOS/" >/dev/null; then
  [ "$dry" = 1 ] || die "quit $(basename "$app" .app) first"
  printf '# %s is running; quit it before the real run\n' "$(basename "$app" .app)"
fi

run cp "$sidecar" "$app/Contents/MacOS/codeaf"
run chmod 755 "$app/Contents/MacOS/codeaf"
# The sidecar is signed on its own first, because the bundle's seal records
# its signature; signing the bundle then re-signs the shell's executable.
run codesign --force --sign - "$app/Contents/MacOS/codeaf"
run codesign --force --sign - "$app"
# Gatekeeper rejects an ad-hoc signature on a quarantined app.
run xattr -dr com.apple.quarantine "$app"
run codesign --verify --strict "$app"
run "$app/Contents/MacOS/codeaf" --version
