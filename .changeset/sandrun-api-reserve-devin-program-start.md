---
"sandrun-api": patch
---

Reserve the Devin worker exec before it starts, so a successor driver attaches to the original exec instead of starting a second worker after a lease handoff.
