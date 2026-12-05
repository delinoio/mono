---
"delino-ui": patch
---

Render the descriptions of `Checkbox`, `TextField`, `Textarea`, `PasswordInput`, `NumberInput`, `Slider`, `Select`, `Switch` and `RadioGroup` in a `div` instead of a `p`. A description with a list or other block content now stays inside the element that `aria-describedby` references after the HTML parser runs.
