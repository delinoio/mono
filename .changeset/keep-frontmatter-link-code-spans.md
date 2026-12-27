---
"delino-i18n": patch
---

Keep a code span inside a frontmatter `link` value when `delino-i18n` localizes and route-checks the value. Before, the value was written with NUL bytes, checked as a different route or not checked.
