---
"delino-cli": patch
---

Keep sync from deleting files through a junction or directory symbolic link on Windows guests. When a parent directory of a removed file became such a link in the guest, sync no longer deletes it, reports a warning and does not count it as deleted. Sync still writes new and changed files through such a link.
