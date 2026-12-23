---
"delino-i18n": patch
---

Read a double-quoted YAML frontmatter `link` value by its decoded text, so an absolute link whose leading slash is a YAML escape (`"\/guide"`, `"\x2fguide"`) is localized and route-checked like the literal spelling.
