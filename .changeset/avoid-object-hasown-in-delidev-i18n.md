---
"@apps/delidev": patch
---

Render the first screen on iOS 15.0 to 15.3, where WebKit lacks `Object.hasOwn`, by picking up the `delino-i18n` runtime that checks own keys with `Object.prototype.hasOwnProperty.call`.
