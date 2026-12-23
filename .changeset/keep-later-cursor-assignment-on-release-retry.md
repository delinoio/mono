---
"@servers/sandrun-api": patch
---

Check the Cursor worker binding before releasing an ended claim, so that a retried release does not end a later assignment of the same request.
