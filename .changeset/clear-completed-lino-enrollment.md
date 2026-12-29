---
"@apps/lino": patch
---

Clear the saved OwnSand enrollment token when Lino detects a completed enrollment or confirms removal. Unfinished enrollment can still retry with the saved token.
