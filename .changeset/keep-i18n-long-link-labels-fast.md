---
"delino-i18n": patch
---

Stop `check` and `translate` from appearing to hang on a Markdown page whose link label wraps over many indented or quoted lines. Scanning such a label took exponential time; it now grows with the length of the page, with the same results.
