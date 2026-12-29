---
"@apps/lino": patch
---

Clear the saved OwnSand enrollment token when My computer or the tray detects a completed enrollment, or when Lino confirms removal. Unfinished enrollment can still retry with the saved token, even if an earlier status response arrives late.
