---
"delino-i18n": patch
---

Pair backticks in frontmatter only within one YAML value. A backtick in one value and a backtick in another no longer hide the `link` field between them, so the link gets the language prefix and the source-only route check rejects an unknown route.
