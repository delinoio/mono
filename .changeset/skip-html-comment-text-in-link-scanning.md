---
"delino-i18n": patch
---

The text of an HTML comment is no longer scanned for links. A link-like text, reference definition or autolink inside a comment is not protected, route-checked or given a language prefix, so a translation can change it, while a real link next to the comment keeps all three.
