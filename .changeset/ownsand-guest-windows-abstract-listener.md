---
"ownsand-agent": patch
---

On Windows, the guest helper now starts an abstract `unix://@name` listener when a file with the same name exists. The file stays unchanged.
