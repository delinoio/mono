---
"ownsand-agent": patch
---

Reject base image generations whose `image.json` is not a regular file, so metadata that links into another generation no longer counts as a complete image during staging, probes, recovery and base-image resolution.
