---
"sandrun-api": patch
---

Stop sending `CreateSandbox` on every poll while OwnSand billing rejects a runner's create. The runner waits with a growing backoff, recovers a sandbox that an earlier uncertain call committed with the read-only lookup, and creates normally once billing clears.
