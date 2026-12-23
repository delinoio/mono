---
"@servers/sandrun-api": patch
---

Run dispatcher passes of different organizations concurrently, so that a slow queued claim check of one organization does not delay dispatch for the others.
