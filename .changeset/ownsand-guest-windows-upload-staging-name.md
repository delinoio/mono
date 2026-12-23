---
"ownsand-agent": patch
---

On Windows, the guest helper now keeps the temporary file of an upload separate from a target whose name Win32 resolves to that temporary file, such as a name with a trailing period or space. Unfinished uploads no longer show at the target.
