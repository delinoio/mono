---
"@servers/sandrun-api": patch
---

Ignore only ASCII white space around `SANDRUN_SECRET_KEYS` entries, as the configuration contract requires. An entry padded with other white space, such as U+00A0, is now invalid.
