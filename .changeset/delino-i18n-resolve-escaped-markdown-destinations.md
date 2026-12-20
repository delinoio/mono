---
"delino-i18n": patch
---

Resolve a Markdown link destination with backslash escapes, character references or a literal `%` to its document route, so English-only routes keep their spelling without a locale prefix, source-only validation accepts them, and a lone `%` no longer fails the tool.
