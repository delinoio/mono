---
"delidev": patch
---

Windows release builds of DeliDev now also write their native log to `delidev.log` in `%LOCALAPPDATA%\io.delino.delidev\logs`, so launches from File Explorer, which have no standard error handle, keep the startup event. The log has no ANSI escapes, follows `DELIDEV_LOG`, and keeps at most three files of about 1 MiB.
