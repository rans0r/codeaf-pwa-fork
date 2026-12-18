#!/usr/bin/env bash
# Install `codeaf pwa` as a systemd user service on the machine you code on.
# Run it from a checkout of this fork; see PWA.md, "Running it as a service".
set -euo pipefail
unset CDPATH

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
  --log FORMAT         text (default) or json, for structured journal lines
  --idle DURATION      let go of a conversation no phone watched this long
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

# A value lands inside a double-quoted word in the unit. systemd reads % as a
# specifier and $ as a variable, so both are doubled; a quote, backslash or
# newline is refused rather than escaped.
quoted() {
  case "$1" in
    *'"'* | *\\* | *$'\n'*) die "a quote, backslash or newline can't go in the unit: $1" ;;
  esac
  local v="${1//%/%%}"
  printf '"%s"' "${v//\$/\$\$}"
}

# codeaf pwa splits its repeatable flags on commas.
listed() {
  case "$2" in *,*) die "$1 can't hold a comma: $2" ;; esac
}

need_value() {
  [ "$#" -ge 2 ] && [ -n "$2" ] || die "$1 needs a value"
  case "$2" in --*) die "$1 needs a value, not $2" ;; esac
}

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
bin="${HOME}/.local/bin"
listen=""
log=""
idle=""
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
    --allow-login) need_value "$@"; listed "$@"; logins+=("$2"); shift 2 ;;
    --root | --repo)
      need_value "$@"
      [ -d "$2" ] || die "$1 $2 is not a folder"
      place="$(cd "$2" && pwd)"
      listed "$1" "$place"
      places+=("$1" "$place")
      shift 2
      ;;
    --origin) need_value "$@"; listed "$@"; origins+=("$2"); shift 2 ;;
    --listen) need_value "$@"; listen="$2"; shift 2 ;;
    --log) need_value "$@"; log="$2"; shift 2 ;;
    --idle) need_value "$@"; idle="$2"; shift 2 ;;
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

exec_line="$(quoted "$codeaf") pwa"
[ -z "$listen" ] || exec_line+=" --listen $(quoted "$listen")"
[ -z "$log" ] || exec_line+=" --log $(quoted "$log")"
[ -z "$idle" ] || exec_line+=" --idle $(quoted "$idle")"
[ -z "$static" ] || exec_line+=" --static $(quoted "$static")"
for login in "${logins[@]}"; do exec_line+=" --allow-login $(quoted "$login")"; done
for origin in "${origins[@]+"${origins[@]}"}"; do exec_line+=" --origin $(quoted "$origin")"; done
i=0
while [ "$i" -lt "${#places[@]}" ]; do
  exec_line+=" ${places[$i]} $(quoted "${places[$((i + 1))]}")"
  i=$((i + 2))
done

# A user service does not read your shell profile, so it gets this shell's
# PATH (absolute folders only) with --bin first: the engine runs your tools.
path_line="$bin"
IFS=: read -r -a path_dirs <<<"${PATH:-/usr/local/bin:/usr/bin:/bin}"
for dir in "${path_dirs[@]+"${path_dirs[@]}"}"; do
  case "$dir" in
    *'"'* | *\\* | *$'\n'*)
      printf 'install.sh: left %s out of the unit'"'"'s PATH: it has a quote or backslash\n' "$dir" >&2
      continue
      ;;
    /*) ;;
    *) continue ;;
  esac
  case ":$path_line:" in *":$dir:"*) continue ;; esac
  path_line+=":$dir"
done
# systemd expands no variables in Environment=, so only % is doubled here.
path_value="\"PATH=${path_line//%/%%}\""

unit="$(
  while IFS= read -r line; do
    case "$line" in
      'Environment=PATH=@PATH@') printf 'Environment=%s\n' "$path_value" ;;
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
service="$units/codeaf-pwa.service"
mkdir -p "$units" "$config/codeaf-pwa"
# A unit someone edited by hand is kept beside the new one, not lost.
if [ -f "$service" ] && [ "$(cat "$service")" != "$unit" ]; then
  cp "$service" "$service.bak"
  printf 'Kept the previous unit as %s\n' "$service.bak"
fi
printf '%s\n' "$unit" >"$service"
printf 'Wrote %s\n' "$service"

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
  sudo tailscale set --operator="${USER:-$(id -un)}"   once, so serve runs without sudo
  tailscale serve --bg http://${listen:-127.0.0.1:8443}
  curl -s http://${listen:-127.0.0.1:8443}/healthz
Then open https://<this machine>.<your tailnet>.ts.net on your phone and add it
to the home screen.
NEXT
