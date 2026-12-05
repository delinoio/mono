---
"accounts-api": minor
"ownsand-api": minor
"sandrun-api": minor
---

Send each log record at error level or above to GlitchTip as an error report when `SENTRY_DSN` is set. An empty `SENTRY_DSN` keeps error reports off. `SENTRY_ENVIRONMENT` and `SENTRY_RELEASE` name the environment and release of the reports, and `server_started` records `error_reports`.
