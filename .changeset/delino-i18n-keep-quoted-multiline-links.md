---
"delino-i18n": patch
---

Read an inline link whose destination, title or closing parenthesis continues on the next line of a block quote or list item as a link. The tool now skips the quote markers and list indentation at that line break, so the destination gets the locale prefix, a changed or removed destination fails validation, an unknown route fails the source-only check, and backticks and heading IDs inside such a link are classified as in an unquoted link.
