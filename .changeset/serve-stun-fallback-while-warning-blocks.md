---
"@servers/ownsand-api": patch
---

Keep STUN serving when packet information is unavailable and the log sink is stalled. The `stun_pktinfo_unavailable` warning no longer delays the fallback path or keeps the process from shutting down.
