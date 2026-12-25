---
"@servers/sandrun-api": patch
---

Stop SandRun from sending a Devin operator message a second time when Devin confirmed it, the write that stores the confirmation failed and the release is retried.
