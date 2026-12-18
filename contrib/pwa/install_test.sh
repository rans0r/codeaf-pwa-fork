#!/usr/bin/env bash
# Checks install.sh without touching the real home folder: run from CI and by
# hand with `contrib/pwa/install_test.sh`.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
fail() {
  printf 'FAIL: %s\n' "$1" >&2
  exit 1
}

mkdir -p "$tmp/code dir/50%" "$tmp/dist" "$tmp/bin" "$tmp/home"
printf '<!doctype html>\n' >"$tmp/dist/index.html"
printf '#!/bin/sh\nexit 0\n' >"$tmp/bin/codeaf"
chmod +x "$tmp/bin/codeaf"

run() { HOME="$tmp/home" XDG_CONFIG_HOME="$tmp/home/.config" "$here/install.sh" "$@"; }

# The dry run prints the unit with every value quoted and % doubled.
unit="$(run --dry-run --bin "$tmp/bin" --static "$tmp/dist" \
  --allow-login me@example.com --allow-login 'you@github' \
  --root "$tmp/code dir/50%" --origin phone.example)"
expected="ExecStart=\"$tmp/bin/codeaf\" pwa --static \"$tmp/dist\" --allow-login \"me@example.com\" --allow-login \"you@github\" --origin \"phone.example\" --root \"$tmp/code dir/50%%\""
grep -qxF "$expected" <<<"$unit" || fail "ExecStart was: $(grep ExecStart <<<"$unit")"
grep -qxF "Environment=PATH=$tmp/bin:/usr/local/bin:/usr/bin:/bin" <<<"$unit" || fail "PATH line"
grep -qxF 'Restart=on-failure' <<<"$unit" || fail "Restart line"
if grep -qE '@(PATH|EXEC)@' <<<"$unit"; then fail "a placeholder was left"; fi
[ ! -e "$tmp/home/.config" ] || fail "the dry run wrote files"

# Refusals.
refused() {
  if run "$@" >/dev/null 2>&1; then fail "accepted: $*"; fi
}
refused --dry-run --root "$tmp/dist"
refused --dry-run --allow-login me@example.com
refused --dry-run --allow-login 'me"x' --root "$tmp/dist"
refused --dry-run --allow-login 'me\\x' --root "$tmp/dist"
refused --dry-run --allow-login me@example.com --root "$tmp/nowhere"
refused --dry-run --allow-login me@example.com --root "$tmp/dist" --static "$tmp/bin"
refused --dry-run --allow-login me@example.com --root "$tmp/dist" --ui "$tmp/dist" --static "$tmp/dist"
refused --allow-login me@example.com --root "$tmp/dist" --no-build --bin "$tmp/home"

# A real run writes the unit and a private env file, and a second run keeps
# the env file the person filled in.
run --no-build --bin "$tmp/bin" --static "$tmp/dist" --allow-login me@example.com --repo "$tmp/dist" >/dev/null
service="$tmp/home/.config/systemd/user/codeaf-pwa.service"
env_file="$tmp/home/.config/codeaf-pwa/env"
[ -f "$service" ] || fail "no unit written"
grep -qF -- "--repo \"$tmp/dist\"" "$service" || fail "--repo missing from the unit"
[ "$(stat -c %a "$env_file")" = 600 ] || fail "env file is $(stat -c %a "$env_file")"
printf 'OPENROUTER_API_KEY=kept\n' >"$env_file"
run --no-build --bin "$tmp/bin" --static "$tmp/dist" --allow-login me@example.com --repo "$tmp/dist" >/dev/null
grep -qx 'OPENROUTER_API_KEY=kept' "$env_file" || fail "a second run replaced the env file"

# systemd's own check of the written unit, where systemd is installed.
if command -v systemd-analyze >/dev/null; then
  systemd-analyze verify "$service" || fail "systemd-analyze verify refused the unit"
fi

echo "install.sh: ok"
