---
"@servers/ownsand-api": patch
---

Judge a relay acceptance or terminal reply by the time the connection received the frame, not the time that connection bookkeeping finished. Before, a reply that arrived before the acceptance deadline could end `Exec`, `AttachExec` or `ReadFile` with `unavailable` when the bookkeeping lock delayed its processing past the deadline. A reply received at or after the deadline still expires.
