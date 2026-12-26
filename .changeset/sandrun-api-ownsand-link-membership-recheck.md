---
"@servers/sandrun-api": patch
---

Check the caller's membership again when SandRun sets or removes an OwnSand link. Before, a member who was removed or demoted while the call ran could still change the link.
