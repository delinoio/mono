---
"ownsand-agent": patch
---

Stop a file operation that reaches a sandbox after its idle deadline from renewing the deadline. The next tick now ends such a sandbox with an idle TTL expiry unless an exec is running.
