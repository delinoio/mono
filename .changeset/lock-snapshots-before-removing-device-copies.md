---
"ownsand-api": patch
---

Lock the affected snapshot rows in one order before a device removal deletes its copy rows, so a removal no longer deadlocks with another removal or a snapshot deletion, and keep a snapshot whose export retry runs on a surviving imported copy when the original device omits it from its inventory.
