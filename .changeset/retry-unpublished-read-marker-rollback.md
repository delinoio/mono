---
"ownsand-agent": patch
---

Retry the removal of a read marker that the guest helper created for a preparation that failed to publish. A same-ID read after the file system recovers now prepares a fresh snapshot instead of failing with `ABORTED`, and fails with `UNAVAILABLE` while the removal still fails.
