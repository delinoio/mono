---
"sandrun-api": patch
---

Return an error from OwnSand unlink and runner profile deletion when ending a deleted runner fails, so the link or profile stays and a retry finishes the runner. A runner that is already being deleted keeps its original end reason.
