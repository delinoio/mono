---
"ownsand-agent": patch
---

Mount host directories into the Linux image and kernel build containers with `--mount type=bind`, so a host path that contains a colon stays literal.
