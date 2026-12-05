---
"ownsand-api": patch
---

Recheck that an accepted relay grant is still admittable before `AuthorizeRelay` returns it. A grant that ended after its acknowledgement now gets a retryable `unavailable` error, so the caller retries with the same `authorization_id`.
