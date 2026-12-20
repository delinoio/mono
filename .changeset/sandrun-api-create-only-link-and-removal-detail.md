---
"@servers/sandrun-api": patch
---

Let `SetOwnSandLink` create a link only when none exists with `create_only`, so a stale first-link form cannot replace the key of a competing link, and mark a blocked replacement of a link that SandRun is removing with a typed `OwnSandLinkRemovalInProgress` detail.
