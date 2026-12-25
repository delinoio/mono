---
"@servers/ownsand-api": patch
---

Apply a sandbox entry of the epoch that the agent announced last even when that epoch sorts below the stored epoch, so an agent that recovers from lost state after a backward clock step can end its sandboxes and release their reservations.
