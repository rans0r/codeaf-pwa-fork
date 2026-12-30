---
kind: fixed
title: The app offers approve on a Bitbucket or folder job when GitHub is not connected
pr: 9
surface: [factory, app]
invalidates:
  - "In a Personal factory without a GitHub login, a job's read never offered approve, so a Bitbucket or folder job at a gate showed only Reject and Tell it, and the phone feed said approving required GitHub. The approve route already took this computer's approval for those jobs; the read now offers it when the request comes from this computer."
---
