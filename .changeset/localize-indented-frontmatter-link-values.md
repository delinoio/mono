---
"delino-i18n": patch
---

A frontmatter `link:` value on the line after a block key, indented deeper than the key and optionally after a comment, is now a document route. The tool adds the language prefix to a plain or quoted route there and the source-only route check rejects an unknown one, as for a value on the key's line. A block scalar or nested mapping under the key stays unchanged.
