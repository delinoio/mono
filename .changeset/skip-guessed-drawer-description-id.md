---
"delino-ui": patch
---

Stop `DrawerContent` from guessing a description reference when the caller gave the content its own `id`, so server markup never points `aria-describedby` at an element that does not exist.
