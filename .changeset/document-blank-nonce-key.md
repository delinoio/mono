---
"@servers/ownsand-api": patch
---

Document in `.env.example` that a blank `NONCE_KEY` or `NONCE_KEY_PREVIOUS` counts as unset, while a nonblank invalid value stops startup.
