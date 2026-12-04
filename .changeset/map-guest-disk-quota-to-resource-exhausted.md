---
"ownsand-agent": patch
---

Report a used-up disk quota (`EDQUOT`) of a file operation on a Linux or macOS guest as `RESOURCE_EXHAUSTED` with a path-free message, instead of `INTERNAL`.
