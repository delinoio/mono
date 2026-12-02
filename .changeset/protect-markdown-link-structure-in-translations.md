---
"delino-i18n": patch
---

Translation validation now protects the structure of Markdown links. It rejects a translation that drops the opening bracket of an inline link, turns a link into an image, or changes a reference link so that it no longer resolves to the same destination. It also protects indented and angle-bracket reference definitions, accepts translated link titles, and treats an escaped `](` in prose as text.
