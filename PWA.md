# codeaf-pwa

This fork of [codeaf](https://github.com/Agent-Field/codeaf) adds one command,
`codeaf pwa`, which serves a phone app and a WebSocket bridge to this machine's
conversations. The app lives in
[rans0r/codeaf-pwa-ui](https://github.com/rans0r/codeaf-pwa-ui).

Everything the fork adds is in `internal/pwabridge/`, `cmd/codeaf/pwa.go`,
`contrib/pwa/`, `internal/manual/chat/phone-app.md`, this file and `.github/`. The only upstream
lines it changes are the `case "pwa"` in `cmd/codeaf/main.go`, one entry in
`cmd/codeaf/beltdoors_test.go` and one line in
`internal/wordlaw/relay_manual.golden`, so a rebase onto a new upstream release
touches three hunks.

## Running it

```sh
go build -o ~/.local/bin/codeaf ./cmd/codeaf
codeaf pwa --root ~/code --static ~/codeaf-pwa-ui/dist --allow-login you@example.com
tailscale serve --bg http://127.0.0.1:8443
```

| flag | meaning |
| --- | --- |
| `--listen` | loopback address, default `127.0.0.1:8443`; anything else is refused |
| `--repo` | a workspace the phone may open, repeatable |
| `--root` | offer every git repository directly inside this folder, repeatable |
| `--static` | the app's built `dist` folder; empty serves the bridge alone |
| `--allow-login` | tailnet logins allowed in, from the `Tailscale-User-Login` header; required |
| `--allow-any-login` | let everyone who reaches the port in instead; only for a port nothing else can reach |
| `--origin` | another host the app may be opened from, if a proxy rewrites `Host` |
| `--idle` | let go of a conversation no phone has watched for this long, default 30m |
| `--log` | `text` or `json` |

The login header is trusted because the bridge listens on loopback and
`tailscale serve` is the only thing in front of it. Anyone with a shell on the
same machine can reach loopback too, so this assumes a machine only you use.

Started outside a project with no `--repo` or `--root`, it refuses rather than
offering your home folder. `/healthz` needs no login and says only that the
bridge is up and its version.

The bridge opens each workspace through the same engine host a terminal window
uses, so the phone is one more window on the same conversation. It arrives
without taking the keyboard and takes it when a message is sent from it.

## Running it as a service

`contrib/pwa/install.sh` builds codeaf from this checkout, optionally builds
the app, and writes a systemd user unit that restarts the bridge if it stops.
It needs Go, and Node 22 with corepack when it builds the app.

```sh
git clone https://github.com/rans0r/codeaf-pwa-ui ~/codeaf-pwa-ui
contrib/pwa/install.sh --allow-login you@example.com --root ~/code \
  --ui ~/codeaf-pwa-ui --enable
sudo loginctl enable-linger "$USER"
sudo tailscale set --operator="$USER"
tailscale serve --bg http://127.0.0.1:8443
```

What each step does:

1. The script installs `codeaf` into `~/.local/bin` (`--bin` to change it,
   `--no-build` to keep the one there) and builds the app's `dist` when given
   `--ui` (`--static` serves a `dist` built elsewhere).
2. It writes `~/.config/systemd/user/codeaf-pwa.service` from
   `contrib/pwa/codeaf-pwa.service`, with `Restart=on-failure`, and
   `~/.config/codeaf-pwa/env`, readable only by you. The env file matters only
   on a machine where codeaf has no saved key: put `OPENROUTER_API_KEY=...`
   there. An existing env file is never replaced. The unit's `PATH` is the
   one of the shell you ran the script from, so the engine finds the same
   tools as in a terminal; a `PATH=` line in the env file replaces it.
3. `--enable` reloads systemd, enables the service and restarts it. Without it
   the script prints the commands. `--dry-run` prints the unit and changes
   nothing.
4. `loginctl enable-linger` keeps your user services running while you are
   logged out and starts them at boot.
5. `tailscale set --operator` lets your user run `tailscale serve` without
   sudo; it is needed once per machine.
6. `tailscale serve` puts the tailnet's HTTPS name in front of the loopback
   port. It needs MagicDNS and HTTPS certificates turned on in the tailnet's
   admin console.

The script writes under `$XDG_CONFIG_HOME` (or `~/.config`), which should be
the same folder the systemd user manager uses; it is unless you set
`XDG_CONFIG_HOME` only in your shell. A missing `--static` folder or a bad
flag makes `codeaf pwa` exit with status 2, which the unit does not restart
on: fix it and run `systemctl --user restart codeaf-pwa`.

Then `curl -s http://127.0.0.1:8443/healthz` should answer, and the app opens
at `https://<machine>.<tailnet>.ts.net`. On the phone, add it to the home
screen from the browser's share or menu button.

Logs: `journalctl --user -u codeaf-pwa -f`; pass `--log json` to the script
for structured lines. The script also takes `--listen`, `--origin` and
`--idle`, passed on to `codeaf pwa`. After pulling a new version of either
repo, run the script again with the same flags; it rebuilds and restarts. A
unit you edited by hand is kept as `codeaf-pwa.service.bak` beside the new
one.

## Layout

| file | what it does |
| --- | --- |
| `protocol.go` | the wire types, shared with the app's `src/lib/protocol.ts` |
| `adapter.go` | the only file that knows codeaf's client: turns a `remote.Client` into an `Engine` |
| `hub.go` | numbers one conversation's events, keeps the last 500 for replay, fans out |
| `fold.go` | keeps the hub's snapshot current; `testdata/fold.json` is the contract the app folds by too |
| `registry.go` | which workspaces are offered, opening and idling their hubs |
| `conn.go` | one phone's WebSocket |
| `server.go` | `/healthz`, `/api/repos`, `/ws`, the static app, login and header checks |

## Protocol

JSON text frames over `/ws`. Every action may carry a `ref`, echoed on the
frame that answers it (`ack`, `error` or `state.snapshot`).

App to bridge:

| type | fields |
| --- | --- |
| `session.attach` | `repo`, `epoch` and `last_seq` from where the app left off (omit both for a fresh snapshot) |
| `turn.submit` | `text`, `mode`: `send` (default), `steer` or `queue` |
| `turn.cancel` | |
| `question.answer` | `question_id`, `kind`, `key` (one of the question's `options`) |
| `approval.respond` | `approval_id`, `decision`: `allow`, `deny` or `always_allow` |
| `keyboard.take` | |
| `settings.effort` | `effort`: `auto`, `low`, `medium`, `high`, `xhigh` or `max` |
| `settings.model` | `model` |
| `rewind.list` | answered with `rewind.points` |
| `rewind.to` | `index`, a point's `index` from `rewind.points` |
| `task.start` | `brief`; a leading `solo` starts it on one worker. `/task`'s `--best` and `--cheap` flags are not read and stay part of the brief |
| `ping` | |

Bridge to app:

| type | fields |
| --- | --- |
| `hello` | `version`, `login`, `repos` |
| `state.snapshot` | `repo`, `snapshot`: `epoch`, `seq`, `title`, `history`, `questions`, `tasks`, `running`, `driving`, `settings`, `truncated` |
| `event` | `repo`, `event`: `seq`, `kind`, and the kind's fields |
| `ack`, `pong` | `ref` |
| `rewind.points` | `ref`, `repo`, `points`: `[{index, label, said}]`, oldest first, at most the newest 50 |
| `error` | `code`, `message`; on `resync` the app attaches again with its epoch and last seq, on `engine_stopped` it attaches again for a fresh snapshot |

Event kinds: `said`, `text`, `reasoning`, `tool_begin`, `tool_output`,
`tool_end`, `retrying`, `notice`, `error`, `turn_done`, `title`, `question`,
`question_closed`, `task`, `driver`, `settings`. A reattach with the same `epoch` and a
`last_seq` the bridge still holds gets an `ack` and the missed events; anything
else gets a snapshot. Seqs count from 1 in each epoch, and a conversation the
bridge let go of and opened again starts a new one.

Actions from one connection reach the engine one at a time, in the order sent,
except `turn.cancel`, which goes at once. A send still waiting when stop is
pressed is answered with an error and not sent.

`settings` is `{model, effort, effort_supported}`, on the snapshot and as an
event that replaces it whole. `effort` is the rung the next turn will use
(`auto` when the model decides), which can differ from the one asked for when
a level set on the model outranks it; `model` or `effort` is left out when the
engine cannot say. The event follows a change made from a phone or anywhere
else.

A `said` event that a `turn.submit` produced carries that submit's `ref`: at
once for a send or a steer, and when its turn starts for a queued message, so
the app can clear its outbox exactly. Every phone on the repo sees it, so a
phone's refs should be unique to it (a random id, not a counter). The fold
ignores it.

The slash commands are actions because the engine reads `/effort high` sent
as a message as words to the model. Every action that changes the
conversation takes the keyboard first, as a send does. They answer `ack`, or
`error` with `bad_request` (an empty field, an effort not on the ladder, a
model named `auto`, index 0, or a rewind point that is gone: read the list
again), `unsupported` (an engine with no effort setting) or `busy` (`rewind.to`
while a turn is running). A rewind point is a message a person said; rewinding
to it drops that message and everything after it, and `said` is its words for
the composer, left out over 8 KiB. After a rewind the bridge starts a new epoch
and sends every phone on the repo a `resync` error, so each attaches again and
gets a fresh snapshot. Sends made between the rewind's ack and that attach
are answered `not_attached`; the app should attach first, then send. A stop
also stops a `task.start` still queued behind it.

## Upgrading upstream

The fork is upstream's release tag plus the `pwa-bridge` commits on top. To
move to a new release:

```sh
git remote add upstream https://github.com/Agent-Field/codeaf  # once
git fetch upstream --tags
git switch pwa-bridge && git pull --ff-only
git switch -c upgrade-vX.Y.Z
git rebase --onto vX.Y.Z vOLD
go test -race ./internal/pwabridge/... && ./scripts/laws.sh
contrib/pwa/install_test.sh
git push -u origin upgrade-vX.Y.Z
```

`vOLD` is the release the branch sits on now:
`git describe --tags --abbrev=0 --match 'v[0-9]*' --exclude '*-*' pwa-bridge`.
Conflicts should only be the three upstream hunks named at the top of this
file.

Open a pull request from `upgrade-vX.Y.Z` into `pwa-bridge` only so CI runs
on it; do not merge it with GitHub's button. Squash or rebase merging writes
new commits, so the release tag would stop being an ancestor of
`pwa-bridge` and the next upgrade's `git describe` would find the old
release. Once CI is green, move the branch:

```sh
git push --force-with-lease=pwa-bridge origin upgrade-vX.Y.Z:pwa-bridge
```

GitHub then shows the pull request as merged. Branch protection that blocks
force pushes on `pwa-bridge` has to allow this one. Any other clone moves with
`git fetch && git reset --hard origin/pwa-bridge`, and an open branch with
`git rebase --onto origin/pwa-bridge <old pwa-bridge commit>`. Then run
`contrib/pwa/install.sh` again on the machine.

When upstream changes `internal/remote` or `internal/session`, `adapter.go` is
the file to fix. If the protocol changes, update `testdata/fold.json` here and
copy it byte for byte to codeaf-pwa-ui's `src/lib/testdata/fold.json`.
