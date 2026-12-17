# codeaf-pwa

This fork of [codeaf](https://github.com/Agent-Field/codeaf) adds one command,
`codeaf pwa`, which serves a phone app and a WebSocket bridge to this machine's
conversations. The app lives in
[rans0r/codeaf-pwa-ui](https://github.com/rans0r/codeaf-pwa-ui).

Everything the fork adds is in `internal/pwabridge/`, `cmd/codeaf/pwa.go`,
`internal/manual/chat/phone-app.md`, this file and `.github/`. The only upstream
lines it changes are the `case "pwa"` in `cmd/codeaf/main.go` and one entry in
`cmd/codeaf/beltdoors_test.go`, so a rebase onto a new upstream release touches
two hunks.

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
| `--allow-login` | tailnet logins allowed in, from the `Tailscale-User-Login` header |
| `--idle` | let go of a conversation no phone has watched for this long, default 30m |
| `--log` | `text` or `json` |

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
| `session.attach` | `repo`, `last_seq` (0 for a fresh snapshot) |
| `turn.submit` | `text`, `mode`: `send` (default), `steer` or `queue` |
| `turn.cancel` | |
| `question.answer` | `question_id`, `kind`, `key` (one of the question's `options`) |
| `approval.respond` | `approval_id`, `decision`: `allow`, `deny` or `always_allow` |
| `keyboard.take` | |
| `ping` | |

Bridge to app:

| type | fields |
| --- | --- |
| `hello` | `version`, `login`, `repos` |
| `state.snapshot` | `repo`, `snapshot`: `seq`, `title`, `history`, `questions`, `tasks`, `running`, `driving`, `truncated` |
| `event` | `repo`, `event`: `seq`, `kind`, and the kind's fields |
| `ack`, `pong` | `ref` |
| `error` | `code`, `message`; on `resync` or `engine_stopped` the app attaches again with its last seq |

Event kinds: `said`, `text`, `reasoning`, `tool_begin`, `tool_output`,
`tool_end`, `retrying`, `notice`, `error`, `turn_done`, `title`, `question`,
`question_closed`, `task`, `driver`. A reattach with a `last_seq` the bridge
still holds gets an `ack` and the missed events; anything older gets a snapshot.

## Upgrading upstream

```sh
git fetch upstream --tags
git rebase --onto vX.Y.Z vOLD pwa-bridge
go test -race ./internal/pwabridge/... && ./scripts/laws.sh
```

When upstream changes `internal/remote` or `internal/session`, `adapter.go` is
the file to fix.
