---
"ownsand-api": patch
---

`ownsand-api` now sweeps the legacy `parts/` prefix when it abandons an export that has no export command ID. Such exports come from before migration 0004. Before, the clean-up job got the malformed `attempts//` prefix, so the legacy parts stayed in the bucket. An export with a command ID still gets a job for only its own `attempts/<id>/` prefix.
