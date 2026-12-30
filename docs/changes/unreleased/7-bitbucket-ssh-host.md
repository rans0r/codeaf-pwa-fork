---
kind: fixed
title: Bitbucket repositories clone over ssh.bitbucket.org and a failed clone says what git said
pr: 7
surface: [factory, docs]
invalidates:
  - "codeaf cloned a Bitbucket repository over ssh at git@bitbucket.org. Bitbucket Cloud moved ssh to ssh.bitbucket.org and refuses ssh at bitbucket.org, so clones now use git@ssh.bitbucket.org."
  - "A failed Bitbucket clone said only \"Clone failed; check that git on this computer can reach this Bitbucket repository, then try again\". It now adds git's own first line for each way it tried, over https and over ssh."
  - "Only a git@bitbucket.org: or https://bitbucket.org/ origin made a folder a Bitbucket folder. An origin at git@ssh.bitbucket.org: or ssh://git@ssh.bitbucket.org/ now counts too."
---

An older `git@bitbucket.org:` origin in a person's own folder still fails to
push; the manual says how to point it at the new host.
