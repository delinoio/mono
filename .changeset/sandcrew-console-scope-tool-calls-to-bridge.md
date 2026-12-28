---
"@console/sandcrew": patch
---

Scope tool call IDs to one bridge process, so a tool call that reuses an ID after a bridge restart no longer overwrites the earlier tool call or inherits its output.
