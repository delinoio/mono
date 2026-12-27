---
"@servers/ownsand-api": patch
---

Bound to 10 seconds the wait of a device removal for the first configuration of the device channel. A stalled configuration no longer holds back the control events that follow while the lease is healthy: the channel closes without a clean-up command and the agent learns of the removal at its next connection.
