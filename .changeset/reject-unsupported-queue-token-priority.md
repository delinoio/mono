---
"@servers/sandrun-api": patch
---

Answer `ListRequests` with `invalid_argument` when a `q1:` or `m1:` page token carries a priority that is not a defined request priority, such as `0` or `32767`. The server previously accepted any 16-bit value and could return an empty page while queued requests remained.
