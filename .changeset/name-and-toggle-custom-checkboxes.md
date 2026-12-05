---
"delino-ui": patch
---

Give custom `Checkbox` controls their visible label as the accessible name in statically rendered markup, and keep an explicit `aria-label` or `aria-labelledby`. Pressing the label of a custom `Checkbox` now toggles the visible checkbox and the hidden input together, so a form reads the checked value.
