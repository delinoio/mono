---
"delino-i18n": patch
---

A Markdown-shaped string in YAML frontmatter, such as a link inside a quoted `description`, is no longer given a language prefix or route-checked. Only the document body is scanned for Markdown routes, while YAML `link` fields still localize.
