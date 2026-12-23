---
"ownsand-agent": patch
---

Report the resolved physical state directory in the `reset` success message, so it names the directory that reset deleted when a symlinked parent is followed by `..`.
