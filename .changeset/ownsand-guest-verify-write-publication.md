---
"ownsand-agent": patch
---

The OwnSand guest helper publishes the same staging file that it validates for a completed upload. If the staging file is gone or its identity cannot be verified, the helper retires the upload and preserves the destination. Use a guest image built with the updated helper to get the fix.
