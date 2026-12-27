---
"delino-cli": patch
---

A SandRun sync no longer treats a Linux or macOS guest file that it cannot look up as absent: it keeps the record of a file from an earlier failed sync, and fails before it would overwrite such a file with unrecorded content.
