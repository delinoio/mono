---
"@apps/sandrun": patch
"@apps/ownsand": patch
---

Keep a failed access token refresh retryable when the identity provider answers with a structured HTTP 429 or 5xx response. The consoles no longer show the ended-session notice for a temporary outage. A rejected refresh token (`invalid_grant`, HTTP 400 or 401) and a missing refresh token still end the session.
