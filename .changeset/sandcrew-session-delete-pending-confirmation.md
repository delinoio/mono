---
"@apps/console": patch
---

Keep a pending session deletion locked when its confirmation is closed and reopened, so the reopened confirmation cannot send a second delete request before the first settles.
