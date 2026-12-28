---
"@servers/sandcrew-api": patch
---

Track agent mode changes reported by the `MODE` configuration option so SandCrew switches back to the asking mode on `ASK` and stops sessions whose adapter leaves `READ_ONLY`.
