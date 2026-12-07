---
"ownsand-agent": patch
---

End a Firecracker disk copy that is not a reflink with the context error when the context ends after the last data chunk, so a canceled create removes the destination disk instead of reporting a successful copy.
