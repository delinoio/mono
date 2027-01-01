---
"@apps/console": patch
---

Reject nonzero command exit codes such as 1e-400 that JavaScript parses as zero when entering a manual SandFlow command result.
