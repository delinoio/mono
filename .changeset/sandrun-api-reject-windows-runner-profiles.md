---
"sandrun-api": patch
---

Reject Windows runner profiles until OwnSand supports Windows guests with outbound networking. Create and update reject a Windows guest for both source types. A profile that an earlier release saved stays visible, but it cannot route work: a dev session on it fails with `failed_precondition`, GitHub jobs and agent demand skip it, it creates no warm runner, and its queued requests end without an OwnSand create.
