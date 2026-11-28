---
"ownsand-api": patch
"ownsand-agent": patch
---

Reconnect devices that hold large sandbox and snapshot inventories. The control plane reconciles the inventory after it receives all parts, and the agent clears acknowledged terminal records after it receives the complete acknowledgement. Deploy the control plane before publishing the agent.
