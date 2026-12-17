# codeaf-pwa

This fork of [codeaf](https://github.com/Agent-Field/codeaf) adds one command,
`codeaf pwa`, which serves a phone app and a WebSocket bridge to this machine's
conversations. The app lives in
[rans0r/codeaf-pwa-ui](https://github.com/rans0r/codeaf-pwa-ui).

Everything the fork adds is in `internal/pwabridge/`, `cmd/codeaf/pwa.go`,
`internal/manual/chat/phone-app.md`, this file and `.github/`. The only upstream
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

```sh
git fetch upstream --tags
git rebase --onto vX.Y.Z vOLD pwa-bridge
go test -race ./internal/pwabridge/... && ./scripts/laws.sh
```

When upstream changes `internal/remote` or `internal/session`, `adapter.go` is
the file to fix.
