---
"delino-i18n": patch
---

Skip a link reference definition that only image references use, such as `[logo]: /icon.svg`, when localizing or route-checking destinations, so an asset path no longer fails with `Unknown document route`.
