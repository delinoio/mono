---
"@servers/sandrun-api": patch
---

Run the queue expiry of each organization in its own bounded goroutine and keep dispatcher passes from waiting for it, so a stalled Devin status check before an expiry no longer delays the dispatch or expiry of other organizations.
