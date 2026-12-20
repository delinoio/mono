---
"ownsand-agent": patch
---

Keep a failed or timed-out Hyper-V create registered, with its files, until the VM stop is confirmed, and report both the original error and any cleanup error, so an unconfirmed stop can be retried instead of leaking a running VM.
