---
"ownsand-sdk": patch
---

Do not count an empty response chunk as relay byte activity, so a silent relay stream of a custom `fetch` ends at its 90-second idle limit.
