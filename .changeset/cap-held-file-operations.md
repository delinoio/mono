---
"ownsand-agent": patch
---

Limit the file operation records held for each sandbox. Evict the oldest idle record at capacity, or return a retryable error when all records are open.
