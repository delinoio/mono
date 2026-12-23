---
"@servers/ownsand-api": patch
---

Check the remaining logical disk capacity of a device without adding the stored allocation to the requested disk. Before, a sum beyond the signed 64-bit range wrapped negative, and the scheduler could place a sandbox on a device whose disk capacity was already held. Such a request now gets the transient `unavailable` result.
