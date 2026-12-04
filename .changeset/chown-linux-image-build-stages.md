---
"ownsand-agent": patch
---

Keep the private stages of a canceled Linux image or kernel build removable by the caller under rootful Docker, remove the kernel download stage of the canceled build from the cache, and report the path of a stage that the wrapper cannot remove.
