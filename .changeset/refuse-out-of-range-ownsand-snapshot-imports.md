---
"ownsand-agent": patch
---

Refuse a snapshot import whose part sizes add up to more than the signed 64-bit range. Before, the free-disk check wrapped and could let such an import start. It now fails with `RESOURCE_EXHAUSTED`.
