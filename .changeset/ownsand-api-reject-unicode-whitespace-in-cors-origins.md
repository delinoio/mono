---
"@servers/ownsand-api": patch
---

Reject Unicode whitespace at the edges of a `CORS_ORIGINS` entry at startup instead of silently trimming it, so a malformed origin no longer loads as an altered origin.
