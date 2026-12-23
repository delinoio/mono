---
"@servers/accounts-api": patch
---

Count the lifetime of the Logto Management API token from the start of the token request, so a delayed token response cannot extend its reuse beyond the one-minute refresh margin.
