---
"@servers/ownsand-api": patch
---

Validate relay control frames on stream 0 before they change the pending echo or the negotiated frame kinds, and discard a rejected frame without closing the connection.
