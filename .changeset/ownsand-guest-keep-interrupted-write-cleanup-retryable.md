---
"ownsand-agent": patch
---

Keep an interrupted write's acquisition record when inspecting its workspace fails inconclusively, such as a transient permission error, so a later sweep retries the cleanup. Retire the record when the workspace is gone, including a parent that became a regular file, or verifiably not the recorded private directory.
