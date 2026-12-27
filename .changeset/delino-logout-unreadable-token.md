---
"delino-cli": patch
---

Keep the sign-in and report an incomplete logout when `delino logout` cannot read the OS keychain or the credential file, and report an unconfirmed revocation only after a revocation request was sent.
