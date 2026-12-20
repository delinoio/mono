---
"@servers/ownsand-api": patch
---

Restore default signal handling when the first termination signal arrives during a drain that a public or metrics listener failure started, so a second signal force-stops the process.
