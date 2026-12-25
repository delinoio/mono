---
"@servers/ownsand-api": patch
---

Keep the device memory allocation queries readable when active legacy reservations together exceed the largest signed 64-bit value. `GetDevice`, `ListDevices`, device limit updates and sandbox placement now report that maximum instead of failing with a numeric overflow, and placement treats the affected device as having no remaining memory.
