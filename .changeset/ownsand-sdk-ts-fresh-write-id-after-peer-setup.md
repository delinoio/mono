---
"ownsand-sdk": patch
---

Generate the `write_id` of a TypeScript `writeFile` after its first transport is selected, so a peer setup that takes 15 minutes or more no longer sends the first request with an expired operation ID.
