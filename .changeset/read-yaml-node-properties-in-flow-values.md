---
"delino-i18n": patch
---

Read anchors and tags in frontmatter flow collections. A quoted `link` key after a property is localized, and a bracket or `link:` text inside a decorated quoted string is no longer read as syntax. A flow collection in an explicit value line (`: actions: [{link: /guide}]`) keeps an exact preserved route.
