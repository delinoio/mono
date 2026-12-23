---
"@servers/ownsand-api": patch
---

Relay `ReadFile` and `WriteFile` requests that do not fit in one relay frame, for example because of a very long path, now fail at once with `invalid_argument` instead of `deadline_exceeded` at the request deadline.
