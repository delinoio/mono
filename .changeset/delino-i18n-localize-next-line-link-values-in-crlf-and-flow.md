---
"delino-i18n": patch
---

A frontmatter `link` value on the line after its key now gets the locale prefix and the document route check in every layout: with CRLF line endings and a following field, and inside a flow mapping. An unknown route in these layouts now fails with the offline diagnostic instead of passing.
