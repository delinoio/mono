---
"delino-gateway": patch
---

Clean up keychain entries from failed or late login writes. Retry cleanup on the next save or logout and warn if logout could not complete the cleanup.
