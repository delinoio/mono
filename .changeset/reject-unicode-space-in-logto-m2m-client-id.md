---
"accounts-api": patch
---

Reject a `LOGTO_M2M_CLIENT_ID` that contains Unicode white space at startup instead of sending it in the Management API token request. Remove the white space from the setting before starting the server.
