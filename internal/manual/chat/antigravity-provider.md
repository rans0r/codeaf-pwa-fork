# Antigravity as a provider — conversations on your Google account through the agy CLI

## Antigravity as a provider — use my Antigravity sign-in, Gemini through agy, no API key

codeaf can use the Antigravity CLI, `agy`, as a provider. It asks for no key: connecting finds the `agy` program, checks `agy login --status`, and adds the models your account lists in `agy models`, such as `antigravity/gemini-helium-high` and `antigravity/gemini-helium-medium`. The models come from your account, so they change when Antigravity's lineup does; connect again to refresh them.

In the terminal, `codeaf connect antigravity` prints, for example, `antigravity is connected · agy 1.6.5 · Google OAuth · models: antigravity/gemini-helium-high, …` and names the first four models then counts the rest. `codeaf connect` then lists `antigravity · connected · your Antigravity sign-in`. In the chat, `/connect` shows an Antigravity row tagged `your Antigravity sign-in · no key`. The first-run provider list and the later `+ add a provider` menu show Antigravity only when `agy` is installed on this computer; `/connect` always lists it. In the desktop app, Settings › Models & providers shows Antigravity beside Claude Code; Check reads the sign-in and lists the models, and the row reads `Google OAuth` when signed in or `Not installed on this computer` when `agy` is missing.

The sign-in stays agy's own. codeaf never reads or keeps it, and the email address agy prints is not stored.

## Antigravity not found or not signed in — agy missing, CODEAF_AGY_BIN, agy login

codeaf looks for `agy` in this order: the path in `CODEAF_AGY_BIN`, then `agy` on your PATH, then `~/.local/bin/agy`, where agy's installer puts it. An app opened from the Dock does not see your shell's PATH, which is why the last place is checked too.

- `Antigravity is not installed here: install the agy CLI, run agy login, or set CODEAF_AGY_BIN to its path` means none of those exist.
- `Antigravity is installed but not signed in: run agy login and sign in` means `agy login --status` said no.
- `Antigravity listed no models` means agy answered but its account listing was empty; sign in again.

Connecting asks Antigravity's service for the model list, so it needs the network.

## How a conversation on Antigravity works — agy does the work with its own tools

A conversation on an Antigravity model is agy working in that conversation's folder. Each turn runs one `agy -p` that continues the same agy conversation, whose id is kept beside the session as `antigravity-session.json`, so agy remembers what it read and did across turns and after codeaf restarts. A conversation that moves to Antigravity from another model hands agy what was said while it was away.

Each of agy's steps shows in the thinking line as `▸ run_command …` or `▸ edit_file …` while it runs, and a long one says `still …` every 20 seconds. agy's commands are written down as `bash` rows with their output, so the next model reads them. agy's file reads and edits are not written down as rows, because agy reports only the path and a summary, not the text it wrote; the changes are on disk.

Edits and commands run without asking. Pushing, opening or merging a pull request, releases and publishing (`git push`, `gh pr create`, `gh pr merge`, `gh release`, `npm publish`, `pnpm publish`, `cargo publish`) are refused.

## What Antigravity cannot do in codeaf yet — codeaf tools, factory stage reports, context window, corrections, pictures, crew seats

- **codeaf's own tools are not handed to agy.** It cannot propose a task, use the team tools or read this manual; it works with its own tools only. The one exception is a call codeaf requires, such as a factory stage's report (`stage_result`): that turn holds agy's answer to the call's schema, and the answer goes back as the call.
- **A message typed into a running turn stops that turn** and starts a new one with your words; agy keeps what it had done.
- **Pictures attached to a message are not passed on.**
- **Crew seats and task models do not list Antigravity models yet.**
- **Its models show no price and no context window**, because agy reports neither. codeaf measures how full a conversation is from what agy's last call read, and assumes a 128,000-token window, so a very long Antigravity conversation can be refused with `context needs shortening before sending` even though agy keeps the conversation itself. Start a new conversation, or a new job, when that happens.
- **The effort setting does not reach it**; agy's model names carry their own tier, such as `-low` or `-high`.

Titles and summaries on Antigravity each run one `agy -p` in plan mode, from an empty folder, so they change nothing.
