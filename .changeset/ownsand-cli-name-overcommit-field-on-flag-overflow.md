---
"ownsand-cli": patch
---

Report an out-of-range `--vcpu-overcommit` value of `device set-limits` as an invalid `limits.vcpu_overcommit_percent` (100 to 400 in steps of 25) instead of a generic flag range error.
