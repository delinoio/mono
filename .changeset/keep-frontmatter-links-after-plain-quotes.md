---
"delino-i18n": patch
---

Keep a frontmatter `link` field visible to localization and the offline route check when a plain YAML scalar before it contains a literal quote, such as `description: The symbol shows a single quote '`. Before, the scanner read that quote as the start of a quoted value and skipped every later field, so the link kept its source-language route and an unknown route passed the check. Actual quoted values and Markdown body links behave as before.
