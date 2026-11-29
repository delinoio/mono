---
"sandrun-cli": patch
---

Return the caller's context error if cancellation or a deadline ends a SandRun Go SDK queue watch during reconnect logging. Skip the gap callback and preserve errors from callbacks that already started.
