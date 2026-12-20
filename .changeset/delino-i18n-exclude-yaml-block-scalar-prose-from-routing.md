---
"delino-i18n": patch
---

Skip YAML block scalar bodies when scanning frontmatter `link:` fields, so a `link:` line inside a literal or folded `description` is no longer route-checked or rewritten with a locale prefix.
