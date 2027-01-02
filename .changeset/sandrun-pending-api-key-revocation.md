---
"@apps/console": patch
---

Keep a reopened personal API key revocation confirmation disabled while an earlier revocation request for the same key is pending, so closing and reopening the dialog cannot send a second request.
