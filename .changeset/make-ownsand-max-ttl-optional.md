---
"@delino/ownsand-protos": minor
"@servers/ownsand-api": minor
"ownsand-agent": minor
---

Accept a sandbox create without `max_ttl`. The sandbox then has no maximum lifetime and ends only by a delete, its `idle_ttl`, a device removal, an organization deletion or a failure. `idle_ttl` stays required and is at most 7 days without `max_ttl`. The control plane places such a sandbox only on a device whose agent supports it. A sandbox without `max_ttl` can hold a pending agent update until it ends.
