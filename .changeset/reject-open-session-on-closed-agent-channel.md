---
"@servers/ownsand-api": patch
---

Return `unavailable` from OpenSession when the agent channel closed before the server accepted the signaling answer, instead of returning a session for a closed channel.
