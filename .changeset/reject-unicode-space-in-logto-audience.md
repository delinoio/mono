---
"accounts-api": patch
---

Reject a `LOGTO_AUDIENCE` that contains Unicode white space at startup instead of using it as the expected token audience. Remove the white space from the setting before starting the server.
