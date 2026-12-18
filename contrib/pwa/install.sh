#!/usr/bin/env bash
# Install `codeaf pwa` as a systemd user service on the machine you code on.
# Run it from a checkout of this fork; see PWA.md, "Running it as a service".
set -euo pipefail

usage() {
  cat <<'USAGE'
Install the codeaf phone bridge as a systemd user service.

Usage:
  contrib/pwa/install.sh --allow-login LOGIN (--root DIR | --repo DIR)...
                         [--ui DIR | --static DIR] [options]

Required:
  --allow-login LOGIN  a tailnet login allowed in, such as you@example.com
                       (repeatable)
  --root DIR           offer every git repository directly inside DIR
                       (repeatable)
  --repo DIR           offer one workspace (repeatable)

The app:
  --ui DIR             a codeaf-pwa-ui checkout to build; its dist is served
  --static DIR         an already built dist folder to serve

Options:
  --origin HOST        another host the app may be opened from (repeatable)
  --listen ADDR        loopback address, default 127.0.0.1:8443
  --bin DIR            where codeaf is installed, default ~/.local/bin
  --no-build           use the codeaf already in --bin instead of building it
  --enable             reload systemd and start (or restart) the service
  --dry-run            print the unit and change nothing
  --help               show this help
USAGE
}

die() {
  printf 'install.sh: %s\n' "$1" >&2
  exit 2
}

# A value lands inside a double-quoted ExecStart word: systemd reads % as a
# specifier, so it is doubled, and a quote, backslash or newline is refused
# rather than escaped.
word() {
  case "$1" in
    *'"'* | *\\* | *$'\n'*) die "a quote, backslash or newline can't go in the unit: $1" ;;
  esac
  printf '"%s"' "${1//%/%%}"
}

need_value() {
  [ "$#" -ge 2 ] && [ -n "$2" ] || die "$1 needs a value"
}

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
bin="${HOME}/.local/bin"
listen=""
ui=""
static=""
build=1
enable=0
dry=0
logins=()
places=()
origins=()

while [ "$#" -gt 0 ]; do
  case "$1" in
    --allow-login) need_value "$@"; logins+=("$2"); shift 2 ;;
    --root | --repo)
      need_value "$@"
      [ -d "$2" ] || die "$1 $2 is not a folder"
      places+=("$1" "$(cd "$2" && pwd)")
      shift 2
      ;;
    --origin) need_value "$@"; origins+=("$2"); shift 2 ;;
    --listen) need_value "$@"; listen="$2"; shift 2 ;;
    --ui) need_value "$@"; ui="$2"; shift 2 ;;
    --static) need_value "$@"; static="$2"; shift 2 ;;
    --bin) need_value "$@"; bin="$2"; shift 2 ;;
    --no-build) build=0; shift ;;
    --enable) enable=1; shift ;;
    --dry-run) dry=1; shift ;;
    --help | -h) usage; exit 0 ;;
    *) usage >&2; die "unknown option: $1" ;;
  esac
done

[ "${#logins[@]}" -gt 0 ] || die "--allow-login is required: the bridge lets in only the logins you name"
[ "${#places[@]}" -gt 0 ] || die "name at least one --root or --repo for the phone to open"
[ -z "$ui" ] || [ -z "$static" ] || die "give --ui or --static, not both"

if [ -n "$ui" ]; then
  [ -f "$ui/package.json" ] || die "--ui $ui is not a codeaf-pwa-ui checkout"
  ui="$(cd "$ui" && pwd)"
  static="$ui/dist"
fi
if [ -n "$static" ] && [ -z "$ui" ]; then
  [ -f "$static/index.html" ] || die "--static $static has no index.html; build the app first"
  static="$(cd "$static" && pwd)"
fi
case "$bin" in /*) ;; *) bin="$(pwd)/$bin" ;; esac
codeaf="$bin/codeaf"

exec_line="$(word "$codeaf") pwa"
[ -z "$listen" ] || exec_line+=" --listen $(word "$listen")"
[ -z "$static" ] || exec_line+=" --static $(word "$static")"
for login in "${logins[@]}"; do exec_line+=" --allow-login $(word "$login")"; done
for origin in "${origins[@]+"${origins[@]}"}"; do exec_line+=" --origin $(word "$origin")"; done
i=0
while [ "$i" -lt "${#places[@]}" ]; do
  exec_line+=" ${places[$i]} $(word "${places[$((i + 1))]}")"
  i=$((i + 2))
done

path_line="$bin:/usr/local/bin:/usr/bin:/bin"
case "$path_line" in *%* | *$'\n'*) die "--bin can't hold % or a newline" ;; esac

unit="$(
  while IFS= read -r line; do
    case "$line" in
      'Environment=PATH=@PATH@') printf 'Environment=PATH=%s\n' "$path_line" ;;
      'ExecStart=@EXEC@') printf 'ExecStart=%s\n' "$exec_line" ;;
      *) printf '%s\n' "$line" ;;
    esac
  done <"$repo_root/contrib/pwa/codeaf-pwa.service"
)"

if [ "$dry" = 1 ]; then
  printf '%s\n' "$unit"
  exit 0
fi

if [ "$build" = 1 ]; then
  command -v go >/dev/null || die "go is not on PATH; install Go or pass --no-build"
  mkdir -p "$bin"
  printf 'Building codeaf into %s\n' "$codeaf"
  (cd "$repo_root" && go build -o "$codeaf" ./cmd/codeaf)
fi
[ -x "$codeaf" ] || die "no codeaf at $codeaf; drop --no-build or pass --bin"

if [ -n "$ui" ]; then
  command -v corepack >/dev/null || die "corepack is not on PATH; install Node 22 or pass --static"
  printf 'Building the app in %s\n' "$ui"
  (cd "$ui" && corepack pnpm install --frozen-lockfile && corepack pnpm build)
  [ -f "$static/index.html" ] || die "the app build left no $static/index.html"
fi

config="${XDG_CONFIG_HOME:-$HOME/.config}"
units="$config/systemd/user"
mkdir -p "$units" "$config/codeaf-pwa"
printf '%s\n' "$unit" >"$units/codeaf-pwa.service"
printf 'Wrote %s\n' "$units/codeaf-pwa.service"

env_file="$config/codeaf-pwa/env"
if [ ! -e "$env_file" ]; then
  (
    umask 077
    cat >"$env_file" <<'ENV'
# Read by codeaf-pwa.service. Only needed when codeaf has no saved key
# (codeaf asks for one the first time you run it in a terminal).
# OPENROUTER_API_KEY=
ENV
  )
  printf 'Wrote %s (only you can read it)\n' "$env_file"
fi

if [ "$enable" = 1 ]; then
  systemctl --user daemon-reload
  systemctl --user enable codeaf-pwa.service
  systemctl --user restart codeaf-pwa.service
  printf 'Started codeaf-pwa; logs: journalctl --user -u codeaf-pwa -f\n'
fi

cat <<NEXT

Next:
  systemctl --user daemon-reload && systemctl --user enable --now codeaf-pwa
                                   (or run this again with --enable)
  sudo loginctl enable-linger "${USER:-$(id -un)}"   keep it running while you are logged out
  tailscale serve --bg http://${listen:-127.0.0.1:8443}
  curl -s http://${listen:-127.0.0.1:8443}/healthz
Then open https://<this machine>.<your tailnet>.ts.net on your phone and add it
to the home screen.
NEXT
