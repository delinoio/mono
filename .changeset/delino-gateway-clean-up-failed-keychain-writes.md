---
"delino-gateway": patch
---

Clean up keychain entries from failed or late login writes. Retry cleanup of failed writes and replaced entries on the next save or logout. Warn if logout could not complete the cleanup.
