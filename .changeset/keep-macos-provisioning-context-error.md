---
"ownsand-agent": patch
---

Return the build context error, together with its cause when it differs, when a macOS image provisioning command is interrupted, so callers can match cancellation and deadline errors with `errors.Is`.
