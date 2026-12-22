---
"ownsand-agent": patch
---

The guest helper now keeps a read marker whose removal failed at read expiry and retries the removal in later sweeps, so a transient file system error no longer leaves a stale marker that makes a later read of the same ID fail with `aborted`.
