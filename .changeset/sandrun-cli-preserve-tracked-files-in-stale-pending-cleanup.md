---
"sandrun-cli": patch
---

Compare stale pending sync paths with the manifest, local tree and skipped directories by the guest path key. A retry of an interrupted sync on a case-insensitive macOS or Windows guest no longer deletes a tracked file such as `Readme.txt` because a pending path spelled `readme.txt` names it.
