---
"ownsand-agent": patch
---

Keep the macOS VM of a failed memory-state restore after its first unconfirmed stop. The create no longer starts a second 10-second stop window or falls back to the disk. It returns the stop error, `ErrVMMayRun` and any create context error, and a later stop retry removes the VM.
