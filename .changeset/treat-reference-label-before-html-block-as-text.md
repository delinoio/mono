---
"delino-i18n": patch
---

Treat a reference definition as ending inside the Markdown block that starts it. A label line whose destination starts another block, such as an HTML block closing tag `</div>`, stays paragraph text, and a title that begins on a later line and would cross a block boundary is dropped while the destination-only definition stays.
