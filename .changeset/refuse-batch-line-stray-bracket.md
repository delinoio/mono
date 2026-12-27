---
"delino-gateway": patch
---

`delino-gateway account connect --batch` now refuses a line that has a stray `}` or `]` after its JSON object. Before, it saved the account and ignored the rest of the line.
