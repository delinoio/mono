---
"delino-i18n": patch
---

Treat a reference-like line whose bare destination has an unmatched unescaped parenthesis, such as `[guide]: /guide)`, as paragraph text. The tool no longer localizes or route-checks it, as CommonMark renders it as prose.
