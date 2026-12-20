---
"delino-ui": patch
---

Keep a `NumberInput` draft with an ASCII dot and a nonzero fraction, such as a number with hundreds of digits in a locale whose decimal separator is a comma, as a fractional draft. `draftRef.hasFraction()` and `isInvalid()` report it and Enter or blur keeps the text instead of restoring the previous value.
