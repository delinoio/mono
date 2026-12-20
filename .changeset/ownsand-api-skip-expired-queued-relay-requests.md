---
"@servers/ownsand-api": patch
---

Stop sending a queued relay request frame whose forwarding deadline passed or whose request context ended before the connection writer reached it, so the expired frame no longer reaches the agent or counts as egress.
