---
"accounts-api": patch
---

`accounts-api` now cuts the pool's pending connection attempts when it shuts down during startup. Before, a `SIGTERM` that arrived while a positive `pool_min_conns` preconnect waited for a stalled database made the process wait for the `connect_timeout` before it exited.
