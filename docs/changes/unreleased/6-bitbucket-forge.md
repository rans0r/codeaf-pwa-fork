---
kind: added
title: Bitbucket repositories can be chosen in Factory setup and run as repository jobs
pr: 6
surface: [factory, app, docs]
invalidates:
  - "Factory setup needed GitHub: its GitHub step could only be passed by connecting GitHub, and Repositories listed only GitHub repositories. With Bitbucket connected, the step (still labelled GitHub) shows the Bitbucket account and moves on, and Repositories lists the person's Bitbucket repositories."
  - "The factory published to Bitbucket only for a folder job whose origin was on bitbucket.org. A job on a repository watched as Bitbucket's now publishes there too, is cloned with the person's own git, and is approved at this computer."
  - "The GitHub poll asked GitHub about every watched repository. It now asks only about repositories watched as GitHub's; repos.json records each one's host under forges."
  - "A Bitbucket pull request was not followed after it opened unless the run itself waited on it. A follow loop beside the GitHub poll now brings its checks, reviews, merge and close onto the job, and tells Jira of a merge."
---

Listing Bitbucket repositories needs the API token's read:workspace:bitbucket
scope, since Bitbucket removed its cross-workspace listing (CHANGE-2770) and
the per-workspace route is the only one left. Setup reads no Bitbucket issues;
work reaches a Bitbucket repository from Jira through a routing rule. Bitbucket
repositories belong to a Personal factory: an organization's runners cannot
clone or push them. A Bitbucket repository's factory.yaml comes from its
checkout and never from a GitHub repository of the same name; the GitHub
follow pass leaves its pull requests alone; a workspace that cannot be listed
hides only itself; and Back from Repositories keeps setup on the GitHub step
so GitHub can be connected too.
