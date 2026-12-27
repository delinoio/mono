---
"@apps/console": patch
"@console/ownsand": patch
"@console/sandcrew": patch
"@console/sandrun": patch
"delino-ui": patch
---

Reject number field text with misplaced digit group separators, such as "1,2,3" or "12,5" in English, instead of reading it as 123 or 125. The field keeps the text and shows its error.
