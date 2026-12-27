---
"@servers/ownsand-api": patch
---

Report a canceled or expired SandRun request as `canceled` or `deadline_exceeded` when it ends during a signing key lookup, not as an invalid service credential.
