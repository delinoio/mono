---
"delino-i18n": patch
"@apps/delidev": patch
---

Check own catalog keys and placeholder values with `Object.prototype.hasOwnProperty.call` instead of `Object.hasOwn`, so DeliDev renders its first screen on iOS 15.0 to 15.3, where WebKit lacks `Object.hasOwn`.
