---
"accounts-api": patch
---

`accounts-api` now treats a `404` on the immediate Paddle subscription cancellation as confirmed only when it carries the Paddle error code `not_found`. Before, an empty, plain-text, unreadable or differently coded `404` let `DeleteBillingAccount` delete the billing account while the Paddle subscription could still be active. Such a `404` now fails the deletion with `unavailable` and changes nothing, so the owner can retry.
