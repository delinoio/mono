---
"delino-ui": patch
---

Keep the UI SDK type parameter on `ToggleGroup` and `ToggleGroupProps`, so a union toggle value types `value`, `defaultValue`, `onValueChange` and `controller` with that union instead of widening it to `string`.
