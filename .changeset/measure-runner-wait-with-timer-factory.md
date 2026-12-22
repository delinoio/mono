---
"@servers/sandrun-api": patch
---

Added an optional wait timer factory to the runner driver, wired through the layer options, so that integration tests can observe and deliver the driver wait timers. The default factory still uses `time.NewTimer`, so the sandbox poll interval, the runner wake and the cancellation behavior do not change.
