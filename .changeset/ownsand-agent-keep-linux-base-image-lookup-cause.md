---
"ownsand-agent": patch
---

Keep the underlying cause when the Linux base image lookup fails for a reason other than a missing file, so the agent log no longer reports a permission error or symbolic link loop as a missing image.
