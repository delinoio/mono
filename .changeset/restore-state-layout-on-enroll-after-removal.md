---
"ownsand-agent": patch
---

Restore the state layout (sandbox, snapshot, VM, image and update directories) when `enroll` finishes an earlier confirmed device removal, so `status` reports empty inventories after re-enrollment before the agent service starts.
