---
"delino-i18n": patch
---

Allow `plural()` calls on a `Translator` that was built without explicit keys, which the wide `string` key type rejected at compile time. An explicit key union still rejects unknown plural groups.
