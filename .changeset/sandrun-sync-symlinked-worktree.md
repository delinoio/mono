---
"delino-cli": patch
---

Sync no longer fails when a symbolic link to a nested Git repository or linked worktree replaces a tracked directory. It deletes the old files in the sandbox and syncs the link.
