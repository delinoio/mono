---
"sandrun-cli": patch
---

Recognize a Unicode whitespace character that the guest stderr capture discarded in two parts, so the failure message no longer gets a truncation ellipsis for it.
