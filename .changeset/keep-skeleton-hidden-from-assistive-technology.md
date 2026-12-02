---
"delino-ui": patch
---

`Skeleton` now always stays hidden from assistive technology. A caller `aria-hidden` prop, including `false` or `undefined`, no longer overrides it.
