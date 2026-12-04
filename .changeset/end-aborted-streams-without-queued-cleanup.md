---
"sandrun-sdk": patch
---

End `watchQueue`, `execDevSession` and `runDevSessionExec` as soon as the caller's signal aborts a pending read, instead of waiting for upstream cleanup that a native async generator queues behind that read.
