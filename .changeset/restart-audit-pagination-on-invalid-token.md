---
"sandrun-console": patch
---

Offer a "Start over" action in the Audit list when a continuation fails because its page token is invalid or expired, so the list reloads from the first page instead of retrying a token that can never succeed.
