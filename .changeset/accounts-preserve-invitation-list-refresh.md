---
"@apps/accounts": patch
---

Keep a pending billing account list refresh after a failed later page. Retrying the failed continuation completes that page and then reads the list again from the first page, so an account created or joined meanwhile appears without a reload.
