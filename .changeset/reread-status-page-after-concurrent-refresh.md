---
"@servers/accounts-api": patch
---

Read a billing status page again when a concurrent refresh changes one of its rows during the deadline check, so a read never returns the copy captured before a grant expiry or a confirmed cancellation.
