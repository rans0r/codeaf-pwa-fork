---
kind: fixed
title: A Bitbucket repository's jobs link to bitbucket.org instead of github.com
pr: 10
surface: [factory, app]
invalidates:
  - "A job's repo_url fell back to https://github.com/<repo> whenever the job had no pull request or issue address, so a Bitbucket repository's job linked to github.com until its pull request opened. A repository watched as Bitbucket's now links to https://bitbucket.org/<repo>."
---
