---
"@servers/sandcrew-api": patch
---

Keep the cleanup of an attempted session creation after the membership of its user ends, so a dev session that a lost create reply left behind is deleted and never adopted.
