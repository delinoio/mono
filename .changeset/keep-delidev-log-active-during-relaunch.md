---
"@apps/delidev": patch
---

Keep the Windows `delidev.log` of a running DeliDev process active when a second DeliDev process starts. A start now rotates the log only when no other process has its file sink open, so a relaunch appends to `delidev.log` and leaves the rotated files intact instead of redirecting the first process into `delidev.log.1`.
