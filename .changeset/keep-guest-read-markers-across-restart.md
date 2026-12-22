---
"ownsand-agent": patch
---

Keep the guest helper's read markers across a helper restart, so a resumed download fails with `aborted` instead of continuing with bytes from a newer version of the file.
