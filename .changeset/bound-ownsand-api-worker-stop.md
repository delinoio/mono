---
"@servers/ownsand-api": patch
---

Bound the wait for background workers during shutdown. A worker that does not stop, for example one blocked on a log output that takes no data, no longer holds back the HTTP drain: after 15 seconds `ownsand-api` logs `worker_stop_timeout`, continues the shutdown and exits with status 1.
