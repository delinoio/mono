---
"ownsand-cli": patch
"@servers/sandrun-api": patch
---

Keep the create sandbox request stable across retries of one idempotency key. The request now owns copies of the labels and the host OS and architecture values, so a caller that changes them after the first attempt no longer makes the control plane reject the retry.
