---
"@servers/ownsand-api": patch
---

An organization create that fails before `COMMIT`, for example on a lost database connection, returns its error without a commit-outcome lookup or a misleading recovery log.
