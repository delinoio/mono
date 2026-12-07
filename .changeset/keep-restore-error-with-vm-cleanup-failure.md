---
"ownsand-agent": patch
---

Keep the restore error discoverable when the macOS VM runtime also fails to stop the VM after a failed restore with a live create context. Both Darwin create paths now return the restore and stop errors joined, so `errors.Is` finds either cause. A canceled context with an unconfirmed stop still reports the cancellation and `ErrVMMayRun` diagnostics and keeps its resources.
