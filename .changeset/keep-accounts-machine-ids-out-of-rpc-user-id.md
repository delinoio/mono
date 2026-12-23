---
"@servers/accounts-api": patch
---

Leave the `user_id` of the Accounts API `rpc` log record empty for a machine-to-machine caller, so an application ID is not logged as a user ID.
