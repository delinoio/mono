---
"sandrun-cli": patch
---

Keep the exec chunk that revealed an output gap available for replay when the caller's absolute deadline passes while the gap callback runs, even before the context reports the expiry.
