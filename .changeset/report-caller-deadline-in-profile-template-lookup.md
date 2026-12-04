---
"sandrun-api": patch
---

Return `deadline_exceeded` or `canceled` when the caller's own deadline or cancellation ends the OwnSand template lookup in `CreateRunnerProfile` and `UpdateRunnerProfile`. A provider deadline while the request is still live keeps returning `unavailable`.
