---
"ownsand-api": patch
---

Lock the snapshot rows of a device removal in one order before it deletes any copy row. Two concurrent removals of devices that hold copies of each other's snapshots no longer deadlock.
