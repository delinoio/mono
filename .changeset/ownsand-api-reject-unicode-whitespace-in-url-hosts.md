---
"@servers/ownsand-api": patch
---

Stop startup when the host of `ACCOUNTS_API_ORIGIN`, `LOGTO_ISSUER`, `LOGTO_JWKS_URL` or `LOGTO_TOKEN_ENDPOINT` contains Unicode whitespace or a control character, with an error that names the setting and omits the value.
