---
"ownsand-agent": patch
---

Complete a file grant when a relay stream ends before the dispatcher returns a terminal error outcome. The grant is no longer left available and unreleased; a retryable error still leaves it available.
