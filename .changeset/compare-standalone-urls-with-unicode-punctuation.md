---
"delino-i18n": patch
---

A line that holds one whitespace-free URL is now compared whole, so a changed path or query after Unicode punctuation such as `。` in the URL is rejected. A URL followed by prose punctuation or text keeps the previous behavior.
