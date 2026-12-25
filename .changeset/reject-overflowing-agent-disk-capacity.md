---
"ownsand-agent": patch
---

Check the remaining disk capacity of a device without adding the stored allocations to the requested disk. Before, a sum beyond the signed 64-bit range wrapped negative, and the agent could create a sandbox on a device whose disk capacity was already held. Such a create now fails with `resource exhausted`.
