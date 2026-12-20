---
"@servers/sandrun-api": patch
---

Stop startup when the hostname of `LOGTO_ISSUER` or `LOGTO_JWKS_URL` contains Unicode whitespace, including percent-encoded whitespace. Correct a malformed hostname before upgrading.
