---
"@apps/console": patch
---

Reuse the failed SandCrew message retry ID after leaving and reopening a chat until a send of that text succeeds, so an already stored message is not duplicated.
