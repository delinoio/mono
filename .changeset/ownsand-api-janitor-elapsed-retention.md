---
"ownsand-api": patch
---

Compute the audit event, ended sandbox, reported usage outbox and storage sample retention cutoffs as elapsed durations in Go, so the database session time zone and daylight saving transitions no longer shift them by an hour. Run each janitor job under its own timeout, so one stalled statement no longer blocks the later jobs.
