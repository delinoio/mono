---
"@servers/ownsand-api": patch
---

Return `failed_precondition` for a create on a macOS device whose complete capability report shows a failed virtualization entitlement check, instead of `unavailable`.
