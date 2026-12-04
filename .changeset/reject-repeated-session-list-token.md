---
"sandcrew-console": patch
---

Reject a repeated session list continuation token with an internal error before the page is committed, so a failed Show more keeps the loaded pages and a failed refresh keeps the previous list.
