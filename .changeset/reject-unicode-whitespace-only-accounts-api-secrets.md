---
"@servers/accounts-api": patch
---

Stop the server at startup when `DATABASE_URL`, `LOGTO_M2M_CLIENT_SECRET`, `RESEND_API_KEY`, `PADDLE_API_KEY` or `PADDLE_WEBHOOK_SECRET` consists only of Unicode white space, such as U+00A0, with an error that names the setting and omits the value.
