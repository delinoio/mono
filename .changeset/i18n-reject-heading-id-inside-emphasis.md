---
"delino-i18n": patch
---

Treat a `{#id}` heading marker inside emphasis, strong emphasis, strikethrough or an inline link or image label as part of the generated anchor, so translation generation and `check` reject a translation that moves an explicit heading ID into such a span.
