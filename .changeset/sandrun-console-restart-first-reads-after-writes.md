---
"@console/sandrun": patch
---

Read the dev session and request lists again after a successful pause, resume, delete or similar write when their first read was still loading, so that Requests shows the state after the write and not the state before it.
