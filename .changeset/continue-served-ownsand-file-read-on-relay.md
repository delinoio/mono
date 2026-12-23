---
"ownsand-cli": patch
---

Continue a `file read` on the relay when the data channel fails after an earlier agent capacity rejection and a later served attempt that stayed quiet. The Go SDK `ReadFile` and `ReadFileFrom` no longer fail with the stale `resource_exhausted` error of that rejection.
