# Factory watches — standing requests that file Factory jobs

## What a Factory watch is — review PRs that list me as reviewer, keep checking pull requests

A **Factory watch** is a standing request you make in chat. It reads a source, files a
Factory job for each item that matches, runs the steps you chose, and when you approve
each job it publishes the way you chose. For example: "review PRs on evolve-storefront
that list me as reviewer, and post the findings on their lines". Another: "check every PR
into release for missing migrations and comment".

It is not an automation. An automation's watch looks on a clock and says a line or runs a
chat task (see "Automations"). A Factory watch files Factory jobs, and those jobs go
through the Factory's own gates: its routing rules, its spending limits, proof, and your
approval.

The only source for now is **bitbucket-pulls**: the open pull requests of repositories the
Factory watches as Bitbucket's. Turn a repository on in the Factory's **Repositories**
first. A watch files one job per pull request per head commit, so a push after a job files
a new job about the new head. Each job is titled `<watch name> · PR #<n>: <title>`.

## Make a Factory watch in chat — ask Afi, factory_watch, steps, start, publish

Say what you want; Afi uses `factory_watch`. Before saving, Afi shows the whole watch and
asks. A watch has:

- **name**: a few words, at most 60 characters.
- **repos**: the watched Bitbucket repositories it reads, as `workspace/name`.
- **filter**, where everything given must hold: **reviewer** `me` (you are a requested
  reviewer); **authors** (display names, nicknames or `me`); **target branches** (the
  branch it merges into); **text** (part of the title or description); **drafts** (draft
  pull requests are left out unless asked for).
- **steps**: one to eight stage sentences, run in order, each written as `name: what it
  does`, for example `critique: review the change at its head commit against our
  conventions`. Proof is added after them.
- **instructions**: your words, which open every job's request.
- **start**: `backlog` (the default; jobs wait for you), `ask` (each asks to start) or
  `auto` (each starts within the Factory's spending limits).
- **publish**: see "What a Factory watch publishes".

A repository the Factory does not watch as Bitbucket's is refused, and Afi names the ones
it does watch.

## What a Factory watch publishes — line comments, one comment or nothing, never a push

Nothing leaves this computer until you approve the job there. Then:

- **line-comments** posts each finding on its file and line of the pull request, as a
  reviewer's comment does: the issue and a general fix, nothing else. Each step reports its
  findings as comments; a step that ran again replaces its own earlier findings, and the
  same finding from two steps is posted once. A line Bitbucket will not anchor (one outside
  the change, say) is posted on the pull request as `path:line: text`. At most 50 comments,
  each up to 1,000 characters.
- **comment** posts the steps' report on the pull request as one comment.
- **nothing** posts nothing; read the report in the Factory.

A Factory watch never pushes to a pull request and never opens one. The job's log ends with
"posted 3 review comments · <link>", "posted the report as a comment · <link>",
"approved · this watch posts nothing", or, when there was nothing to post, "found nothing
to post; nothing was posted".

## Change, pause or delete a Factory watch — list, ids, jobs already filed

Ask Afi to list your watches; each shows its id, filter, steps, start and publish. A change
names only what changes ("make my review watch ask before starting"). **Pause** stops a
watch filing anything until you **resume** it; **delete** removes it. A job a watch has
already filed keeps the steps and publishing the watch decided for it, even after a change
or delete.

A watch whose start is `ask` or `auto` keeps a routing rule named `watch <id>` at the top of
the Factory's routing rules; a `backlog` watch needs none. Saving or deleting the watch
keeps that rule in step.

## Factory watch limits and scopes — 20 watches, read:user:bitbucket

- At most 20 watches. Each runs one to eight stage sentences before proof, and its instructions are up to 4,000 characters.
- Each watch is read about once a minute while codeaf is open, alongside the Bitbucket pull
  requests the Factory follows. A watch whose read keeps failing is retried less often.
- A filter that says `me` needs the Bitbucket token's `read:user:bitbucket` scope to know
  which account is yours. Without it that watch files nothing, and its source's trouble line
  says the token needs that scope. A watch that names nobody needs no extra scope.
