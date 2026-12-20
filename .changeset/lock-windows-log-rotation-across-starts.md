---
"@apps/delidev": patch
---

Serialize the Windows log rotation of two DeliDev starts through a lock file in the log directory, so that two concurrent starts on an oversized `delidev.log` keep every rotated generation instead of dropping the previous `delidev.log.1`.
