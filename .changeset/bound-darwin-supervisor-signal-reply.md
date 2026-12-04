---
"ownsand-agent": patch
---

Bound the wait for the macOS guest supervisor's reply to a pause, resume or kill signal. A supervisor that stops answering no longer blocks the sandbox lifecycle call forever: the signal fails with a timeout, later signals fail fast without reading a stale reply, and the supervisor is torn down so that Delete can clean up the sandbox.
