---
"@servers/accounts-api": patch
---

Leave `user_id` empty in the `auth_rejected` log record when a valid machine-to-machine token is rejected, instead of writing the Logto application ID as a user ID.
