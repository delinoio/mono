---
"@apps/console": patch
"delino-ui": patch
---

Keep an unsaved SandRun dev session limit draft tied to its visible text when the language changes, so an English invalid draft such as `1,00` submits the German decimal value of one session instead of the cached English value of 100.
