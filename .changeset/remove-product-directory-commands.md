---
"@apps/delino-docs": patch
"@servers/ownsand-api": minor
"@servers/sandrun-api": minor
"ownsand-sdk": minor
"sandrun-sdk": minor
"delino-cli": minor
---

Remove organization creation, deletion, ownership transfer and membership management from OwnSand and SandRun. Use Delino Console to manage teams and invitations. Remove manual OwnSand link setup from SandRun scripts. SandRun uses the same organization without an OwnSand API key. The hosted APIs return `unimplemented` for retired RPCs.
