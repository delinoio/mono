---
"ownsand-agent": patch
---

Accept a `TMPDIR` that starts with a hyphen in the Linux rootfs builder. The scratch and stage directories are now created with `mktemp --`, so such a value names a relative directory and is no longer read as a `mktemp` option.
