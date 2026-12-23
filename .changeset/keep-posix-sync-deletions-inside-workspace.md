---
"sandrun-cli": patch
---

Keep sync from deleting files through a symbolic link on Linux and macOS guests. When a parent directory of a removed file became a symbolic link in the guest, sync now keeps the file, reports a warning and does not count it as deleted.
