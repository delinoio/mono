---
"sandcrew-bridge": patch
---

Reject ACP messages that carry both a method and a result or error, report them as protocol errors, and fail the matching outstanding call instead of running a request or notification handler.
