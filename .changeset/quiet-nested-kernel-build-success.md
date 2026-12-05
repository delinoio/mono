---
"ownsand-agent": patch
---

Keep the nested kernel builder's success line off the standard output of `build-image.sh`, so a failure after the kernel step no longer follows a misleading `wrote` line. The full build prints one summary after publication, and the standalone `build-kernel.sh` output does not change.
