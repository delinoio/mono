---
"sandrun-api": patch
---

Ignore a repeated GitHub `in_progress` delivery for a running request before it looks up or locks the bound runner, so it cannot wait on a runner that teardown holds.
