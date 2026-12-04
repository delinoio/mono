---
"ownsand-agent": patch
---

Report a Hyper-V pause or resume whose wait timed out as an unconfirmed VM state. The runtime then reads the live state before its next pause, resume or snapshot, and a snapshot that ends this way marks its source state as uncertain.
