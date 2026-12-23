---
"ownsand-agent": patch
---

On Windows, a service stop now keeps the exit code of a payload that exited before the console interrupt. It no longer reports a stop failure for that payload.
