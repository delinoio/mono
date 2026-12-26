---
"@servers/sandrun-api": patch
---

Record an invitation revocation only at a time when the invitation is still pending. A revocation that reaches the expiry time now fails and changes nothing.
