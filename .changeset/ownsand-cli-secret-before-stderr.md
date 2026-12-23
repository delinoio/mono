---
"ownsand-cli": patch
---

In text mode, `member invite`, `enrollment-token create` and `api-key create` now write the one-time secret to standard output before they write the other fields and the warning to standard error. A stalled writer of standard error no longer delays the secret.
