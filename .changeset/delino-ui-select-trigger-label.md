---
"delino-ui": patch
---

Fix the `Select` trigger label. It now follows the caller's `isItemEqualToValue`, drops the label of a declared option that has disappeared, leaves out `hidden` and `aria-hidden` option content, and reads options passed as iterables such as a `Set`.
