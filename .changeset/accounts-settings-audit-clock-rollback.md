---
"@servers/accounts-api": patch
---

Keep the order of billing settings changes when the server clock moves backward. `UpdateAutoTopUpSettings` and `UpdateAlertSettings` no longer store a settings or audit time earlier than that of a previous settings change on the same billing account.
