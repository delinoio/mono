---
"@servers/ownsand-api": patch
---

Stamp the device removal tombstone after the wait for the control event delivery lock, so that a removal or an organization deletion that waits for the lock at commit no longer shortens the 1-year tombstone retention.
