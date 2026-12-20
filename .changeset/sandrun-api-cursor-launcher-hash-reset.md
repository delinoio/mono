---
"@servers/sandrun-api": patch
---

Reset the shell's command hash before the Cursor installer script probes the newly installed `agent` launcher, so that a broken launcher that is later on `PATH` no longer hides the new one.
