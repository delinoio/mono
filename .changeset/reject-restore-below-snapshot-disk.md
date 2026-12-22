---
"ownsand-agent": patch
---

Reject a snapshot restore whose requested disk is below the actual capacity of the snapshot disk. Legacy snapshots can hold a larger disk than their recorded size. The create now fails with the unsupported-resource error before the agent registers a VM, attaches a disk or restores a memory state, and keeps the snapshot.
