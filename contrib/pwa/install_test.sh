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

bin="$tmp/my bin"
mkdir -p "$tmp/code dir/50%" "$tmp/code dir/\$HOME" "$tmp/dist" "$bin" "$tmp/home"
printf '<!doctype html>\n' >"$tmp/dist/index.html"
printf '#!/bin/sh\nexit 0\n' >"$bin/codeaf"
chmod +x "$bin/codeaf"

# The unit takes the caller's PATH: absolute folders only, --bin first, once.
run() {
  PATH="$bin:/usr/bin:/bin:relative" HOME="$tmp/home" XDG_CONFIG_HOME="$tmp/home/.config" \
    /bin/bash "$here/install.sh" "$@"
}

# The dry run prints the unit with every value quoted and % doubled.
unit="$(run --dry-run --bin "$bin" --static "$tmp/dist" --log json \
  --allow-login me@example.com --allow-login 'you@github' \
  --root "$tmp/code dir/50%" --repo "$tmp/code dir/\$HOME" --origin phone.example)"
expected="ExecStart=\"$bin/codeaf\" pwa --log \"json\" --static \"$tmp/dist\" --allow-login \"me@example.com\" --allow-login \"you@github\" --origin \"phone.example\" --root \"$tmp/code dir/50%%\" --repo \"$tmp/code dir/\$\$HOME\""
grep -qxF "$expected" <<<"$unit" || fail "ExecStart was: $(grep ExecStart <<<"$unit")"
grep -qxF "Environment=\"PATH=$bin:/usr/bin:/bin\"" <<<"$unit" || fail "PATH line was: $(grep PATH= <<<"$unit")"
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
refused --dry-run --allow-login me@example.com,you@example.com --root "$tmp/dist"
refused --dry-run --allow-login --enable --root "$tmp/dist"
refused --allow-login me@example.com --root "$tmp/dist" --no-build --bin "$tmp/home"

# A real run writes the unit and a private env file, and a second run keeps
# the env file the person filled in.
run --no-build --bin "$bin" --static "$tmp/dist" --allow-login me@example.com --repo "$tmp/dist" >/dev/null
service="$tmp/home/.config/systemd/user/codeaf-pwa.service"
env_file="$tmp/home/.config/codeaf-pwa/env"
[ -f "$service" ] || fail "no unit written"
grep -qF -- "--repo \"$tmp/dist\"" "$service" || fail "--repo missing from the unit"
[ "$(stat -c %a "$env_file")" = 600 ] || fail "env file is $(stat -c %a "$env_file")"
printf 'OPENROUTER_API_KEY=kept\n' >"$env_file"
run --no-build --bin "$bin" --static "$tmp/dist" --allow-login me@example.com --repo "$tmp/dist" >/dev/null
grep -qx 'OPENROUTER_API_KEY=kept' "$env_file" || fail "a second run replaced the env file"
[ ! -e "$service.bak" ] || fail "an unchanged unit was backed up"

# A hand-edited unit is kept as .bak when the script writes a new one.
printf '# edited\n' >>"$service"
run --no-build --bin "$bin" --static "$tmp/dist" --allow-login me@example.com --repo "$tmp/dist" >/dev/null
grep -qx '# edited' "$service.bak" || fail "the edited unit was not kept"
grep -q '# edited' "$service" && fail "the edit is still in the new unit"

# systemd's own check of the written unit, where systemd is installed.
if command -v systemd-analyze >/dev/null; then
  # It exits 0 on some warnings, such as a bad Environment= line, so any line
  # about this unit fails. Lines about the machine's own units are not ours.
  out="$(systemd-analyze verify "$service" 2>&1)" || fail "systemd-analyze: $out"
  ours="$(grep -F -e "$service" -e 'codeaf-pwa.service' <<<"$out" || true)"
  [ -z "$ours" ] || fail "systemd-analyze: $ours"
  # And the unit with every awkward value, from the dry run above.
  mkdir "$tmp/odd"
  printf '%s\n' "$unit" >"$tmp/odd/codeaf-pwa.service"
  out="$(systemd-analyze verify "$tmp/odd/codeaf-pwa.service" 2>&1)" || fail "systemd-analyze: $out"
  ours="$(grep -F 'codeaf-pwa.service' <<<"$out" || true)"
  [ -z "$ours" ] || fail "systemd-analyze: $ours"
fi

echo "install.sh: ok"
