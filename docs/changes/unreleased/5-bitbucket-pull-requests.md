---
kind: added
title: Factory jobs on a folder whose origin is on Bitbucket Cloud open their pull requests there
pr: 5
surface: [factory, app, docs]
invalidates:
  - "The factory published only to GitHub: a folder job whose origin was on bitbucket.org finished on its local branch. Such a job now pushes its branch with the person's own git and opens a draft pull request on Bitbucket Cloud through the Bitbucket connector, or, with none connected, finishes with Bitbucket's create-pull-request link."
  - "A Personal factory with GitHub not connected could not approve a folder job's start, plan or steps (Sign in to GitHub before approving this job). The person at this computer now approves them, recorded as this computer's, and a computer approval may publish a folder job on Bitbucket."
  - "Settings › Connectors had no Bitbucket connector. A hand-written Bitbucket connector now takes the Atlassian email in its own box beside an API token made with scopes; a token pasted alone is refused with words saying to add the email."
  - "Open a pull request on a finished folder job needed the folder's origin on GitHub. It now also works for an origin on Bitbucket with Bitbucket connected."
---

The push never uses a codeaf token: it is the person's git, ssh key and
credential helper, exactly as a push from their terminal. The connector's
check reads /2.0/user and counts a 403 (no user scope) as a known token.
`codeaf factory bitbucket connect [--email] | status | disconnect` does the
same from a terminal. A routing rule may now send work to an absolute folder,
so a Jira project can feed a Bitbucket checkout. Bitbucket Data Center, required
approvals and review comments are not read. Also adds
contrib/pwa/install-macos-app.sh, which swaps a build into an installed
WorkAF.app as its codeaf sidecar.

Every git the factory starts now also tells ssh to ask nothing (an askpass
that declines, SSH_ASKPASS_REQUIRE=force), so a passphrase or unknown host
key fails a push at once instead of holding it; the person's core.sshCommand
and their own SSH_ASKPASS are kept. A merge Bitbucket queues (202) is waited
on through its task status and never recorded as merged before it is; a
rebase merge is sent as rebase_fast_forward. An organization factory refuses
a routing rule that names a folder.
