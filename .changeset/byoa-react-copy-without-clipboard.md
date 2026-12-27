---
"@delino/byoa-react": patch
---

The copy controls no longer throw in a page without the Clipboard API, for example in an insecure context. The text stays visible, so the user can select it.
