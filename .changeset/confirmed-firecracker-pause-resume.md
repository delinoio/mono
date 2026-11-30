---
"ownsand-agent": patch
---

Confirm the Firecracker sandbox state when a pause or resume reply is lost. An unavailable state check returns a retryable error and the next pause or resume reaches Firecracker.
