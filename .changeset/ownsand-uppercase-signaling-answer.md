---
"@servers/ownsand-api": patch
---

Accept a signaling answer that spells the session ID in uppercase hex. Before, `OpenSession` failed with `unavailable` after the signaling deadline and the server revoked the session.
