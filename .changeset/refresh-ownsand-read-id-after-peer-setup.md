---
"ownsand-sdk": patch
---

Generate the `read_id` of a TypeScript `readFile` after the transport selection succeeds, right before the first request. A peer setup that takes 15 minutes or more no longer makes the agent reject the first request as an expired read. After the first request, the read keeps its `read_id` and its next offset.
