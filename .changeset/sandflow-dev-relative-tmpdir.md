---
"@servers/sandflow-api": patch
---

Resolve a relative `TMPDIR`, `TMP` or `TEMP` against the invoking directory in the SandFlow API development launcher so its Go build and server use the same temporary directory.
