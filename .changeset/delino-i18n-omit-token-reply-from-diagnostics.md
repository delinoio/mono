---
"delino-i18n": patch
---

Keep the token reply out of the `localization_failed` message when a login or refresh cannot read or decode a successful reply. The message is now fixed text, because the JSON decoder error could quote credential values.
