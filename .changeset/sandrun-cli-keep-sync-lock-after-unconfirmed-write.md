---
"sandrun-cli": patch
---

Keep the sync lock and the created-file evidence after a write whose outcome is unknown. A final chunk that was lost, retried and rejected before admission, or a journal write with an unknown outcome, no longer releases the lock, and a case-only rename of a recovered file on a case-insensitive guest keeps evidence for the new spelling.
