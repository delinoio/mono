---
"ownsand-agent": patch
---

The base image probe now reports the image as deferred with the context error when its context ends during a failed lock or backup recovery, instead of reporting a missing image.
