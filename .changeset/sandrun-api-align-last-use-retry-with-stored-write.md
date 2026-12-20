---
"@servers/sandrun-api": patch
---

Record the last use of a personal API key one minute after the stored write when another instance already wrote it less than a minute earlier. An instance no longer waits a full minute after its own skipped update, so the stored time no longer lags behind continuous use.
