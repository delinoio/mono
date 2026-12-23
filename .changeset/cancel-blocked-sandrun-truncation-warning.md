---
"sandrun-cli": patch
---

Stop a blocked standard error write of the lost-output warning from keeping `sandrun session exec` and `sandrun session attach` running after one interrupt, and omit the interrupt diagnostic when standard error was abandoned.
