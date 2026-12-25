---
"ownsand-agent": patch
---

The Linux guest helper now keeps the real exit status and reports `timed_out=false` when the direct child of an exec exited before the timeout but the helper had not reaped it yet when the timeout fired. It also sends no timeout signal to the process group of that command, so a descendant that still runs is left alone. A direct child that still runs at the deadline keeps the existing timeout cleanup.
