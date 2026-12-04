---
"delino-ui": patch
---

Keep exact step offsets for NumberInput and Slider values with 16 digits when the step is a whole number above one, so Increase from 2000000000000004 with step 2 returns 2000000000000006.
