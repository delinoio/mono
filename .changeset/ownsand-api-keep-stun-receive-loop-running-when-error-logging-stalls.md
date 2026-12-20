---
"@servers/ownsand-api": patch
---

Log STUN send failures through a bounded queue so that a stalled debug log sink no longer stops the STUN receive loop or delays shutdown.
