---
"@servers/accounts-api": patch
---

Report an invalid `window_start` timestamp of a usage report as `window_start must be a valid timestamp`, apart from a missing one, and date the `organization_unlinked` audit event with the stored unlink time, which is never before the link time.
