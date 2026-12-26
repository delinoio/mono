---
"sandrun-cli": patch
---

Keep the Git file selection and the file reads of `sync` in one local directory. A local directory that is renamed, removed or replaced while `sync` selects the files now fails the sync before any guest write, instead of uploading a mix of two worktrees.
