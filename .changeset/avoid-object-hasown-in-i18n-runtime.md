---
"delino-i18n": patch
---

Check own catalog keys and placeholder values with `Object.prototype.hasOwnProperty.call` instead of `Object.hasOwn`, so apps that bundle the runtime render their first screen on iOS 15.0 to 15.3, where WebKit lacks `Object.hasOwn`.
