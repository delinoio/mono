---
"delino-ui": patch
---

Keep the `100vh` toast block-size bound in browsers without `dvh`. The `100dvh` bound now applies only inside `@supports (height: 100dvh)`, so a browser that does not know `dvh` no longer drops the `max-height` of the toast region and the toasts.
