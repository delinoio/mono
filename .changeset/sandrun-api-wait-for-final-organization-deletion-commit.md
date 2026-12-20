---
"@servers/sandrun-api": patch
---

Wait for an in-flight final organization deletion transaction to settle before the recovery read classifies its outcome. A deletion that was still committing is no longer treated as a rollback, so its abort steps no longer run. A recovery read that times out stays unconfirmed and runs no abort steps.
