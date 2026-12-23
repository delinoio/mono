---
"@servers/sandrun-api": patch
---

Wait for a still pending unlink `COMMIT` before reconciling the OwnSand client cache after a lost reply, so the instance does not keep the client of a removed link.
