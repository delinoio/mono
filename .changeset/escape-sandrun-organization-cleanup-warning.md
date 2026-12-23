---
"sandrun-cli": patch
---

Escape control characters and other nonprintable text in the warning that `sandrun org delete` and `sandrun member leave` print when they cannot clear the saved organization. The warning now starts with `warning:`, like the other CLI warnings.
