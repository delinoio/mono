---
"@apps/delidev": patch
---

Keep DeliDev starting on Windows when it cannot open its log file and also cannot write to stderr, for example with a broken inherited pipe. The app now ignores the failed diagnostic write instead of stopping.
