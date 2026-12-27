---
"byoa": patch
---

`byoa` now ignores a program in the current directory and continues to search the rest of `PATH`. Before, a relative or empty `PATH` entry with such a program hid all later entries, so `byoa` could report an installed agent as not installed or select another copy.
