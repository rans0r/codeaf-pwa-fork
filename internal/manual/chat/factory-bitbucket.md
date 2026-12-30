# Bitbucket pull requests from the factory

## Bitbucket repositories in factory setup — set up the factory without GitHub, the step still called GitHub

With Bitbucket connected (see "connect Bitbucket"), **Set up the Factory**
needs no GitHub. The step the setup calls **GitHub** shows your Bitbucket
account and moves on to **Repositories** by itself; its name stays GitHub.
To add GitHub as well, press **Back** on Repositories: the step then stays
put until you connect GitHub or continue. Repositories lists every repository in your Bitbucket workspaces, beside any
GitHub ones. Choose them, then for each pick an existing checkout (its
`origin` must be that repository on bitbucket.org) or let setup clone it with
your own git. Setup reads no issues from a Bitbucket repository; its work
comes from Jira, through a routing rule such as
`then: {repo: my-workspace/api, start: ask}`.

The factory's **Repositories** page offers your Bitbucket repositories too,
and one turned on there is watched as Bitbucket's. Listing them needs the
token's `read:workspace:bitbucket` scope; without it the listing is refused
with "the API token may need the read:workspace:bitbucket scope to list your
workspaces". A workspace Bitbucket will not list (an IP allowlist, say) is
left out and the others are still offered. A Bitbucket repository's
`.codeaf/factory.yaml` is read from its checkout, never from GitHub.

A job on a Bitbucket repository runs in a worktree of its checkout like any
repository job. Its start, plan, steps and proof are approved at this
computer, since Bitbucket gives the factory no identity to approve under, and
approving the proof publishes it to Bitbucket as below. A Bitbucket
repository with no checkout yet is cloned with your own git when its first
job starts.

## Bitbucket pull requests — a Bitbucket repository or a folder whose origin is on bitbucket.org, Jira to Bitbucket

The factory can finish a job as a pull request on Bitbucket Cloud. It does so
for a job on a Bitbucket repository the factory watches, and for a job on a
folder on this computer whose `origin` remote is on
bitbucket.org (`https://bitbucket.org/<workspace>/<repo>.git` or
`git@ssh.bitbucket.org:<workspace>/<repo>.git`). Jira can feed that folder: a
routing rule may name the folder as its repository, for example
`then: {repo: /Users/me/code/widget, start: ask}`, so a Jira project's
tickets become jobs there ("send a Jira project to a repository"). Only a
Personal factory takes such a rule; an organization's refuses it.

Such a job holds for approval in Manual like any folder job. Approving it at
this computer publishes instead of landing it on its local branch: the job's
branch is pushed to the folder's `origin` (never forced, your checkout
untouched) and a draft pull request is opened into the repository's main
branch by the account of the Bitbucket connector. The commit's approval line
reads `computer`. Later approvals on the open pull request, such as a repair
or marking it ready, are also this computer's. GitHub folders keep their rule.

After that the job follows the pull request like a GitHub one: its build
statuses, approvals, conflicts and merge, and a Jira ticket gets the same
comment with the pull request's link when it opens and when it merges.

A finished folder job on Bitbucket (in any mode) also offers **Open a pull
request** while Bitbucket is connected.

## review requests — Bitbucket pull requests that ask you to review, review comments on lines

To have the Factory review pull requests that list you as a reviewer, make a **Factory
watch** in chat: "review PRs on evolve-storefront that list me as reviewer, and post the
findings on their lines". It files a job for each pull request at each head commit, runs
the steps you chose without changing the checkout, and when you approve the job it posts
the findings on their files and lines as the connected Bitbucket account. It never pushes
to the pull request. See "Factory watches".

## pushing to Bitbucket — your own git, ssh key, credential helper

Every push to Bitbucket is your own git, exactly as `git push` in a terminal
in that folder: your ssh key for a `git@ssh.bitbucket.org:` origin, your
credential helper (such as the macOS keychain) for an https one. Bitbucket
moved ssh to `ssh.bitbucket.org` and refuses ssh at `bitbucket.org`, so an
older `git@bitbucket.org:` origin must be changed
(`git remote set-url origin git@ssh.bitbucket.org:<workspace>/<repo>.git`). codeaf adds
no token of its own. It cannot answer a prompt, so a key with a passphrase
must be in your ssh agent, the host must already be in your known hosts, and
an https origin needs a credential your helper already keeps; a question ssh
would ask fails at once rather than waiting. Your `core.sshCommand` is kept. A push git refuses fails the publish with git's own words and
a Retry.

## connect Bitbucket — Settings › Connectors › Bitbucket, codeaf factory bitbucket connect

Connect it on the Connectors page (**Bitbucket**, with your Atlassian email and the API token; see
"Connect Bitbucket") or from the terminal on that computer:

```sh
codeaf factory bitbucket connect --email you@example.com
```

The terminal asks for the API token without showing it (or reads it from
stdin); leave out `--email` only for a workspace or repository access token.
It keeps the token only if Bitbucket accepts it: "bitbucket is
connected · <nickname> · factory pull requests on bitbucket.org open as this
account". A
refused token keeps nothing: "bitbucket did not connect ·" and the reason.
`codeaf factory bitbucket status` says "bitbucket · connected" or "bitbucket ·
not connected"; `codeaf factory bitbucket disconnect` removes it. Both doors
keep the one connector row.

## Bitbucket not connected — pushed, open the pull request yourself

With no Bitbucket connection the push is the whole publish. Approving the job
pushes its branch with your git and finishes it with "pushed <branch> · open
the pull request: https://bitbucket.org/<workspace>/<repo>/pull-requests/new?source=<branch>&t=1",
the page Bitbucket offers after any push. The job is done; codeaf does not
follow that pull request, read its builds or merge it. Connect Bitbucket
before approving to have it opened and followed.

## what Bitbucket support cannot do — Data Center, Bitbucket issues, organizations, required approvals

- **Bitbucket Cloud only.** Bitbucket Data Center or Server (an origin under
  `/scm/` or on your own host) is not recognized, and such a folder lands on
  its local branch as before.
- **No Bitbucket issues.** The factory reads no issues from a Bitbucket
  repository; Jira or another feed sends it work.
- **This computer only.** Bitbucket repositories belong to a Personal
  factory; an organization's runners cannot clone or push them.
- **Only Manual publishes on approval** for a folder job. A folder job in another mode
  finishes on its local branch; Open a pull request then opens one.
- **Required approvals are not read.** Bitbucket keeps them in branch
  restrictions, which need an admin's token, so Bitbucket enforces them when
  the merge is asked for. Every approval on the pull request counts as
  trusted, and review comments are not read into the job.
