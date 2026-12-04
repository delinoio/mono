---
"ownsand-agent": patch
---

Bound the Windows launcher wait for the payload to exit after it terminates the payload job. If the exit stays unconfirmed for 10 seconds, the launcher closes the job handle and returns an error, so the service no longer stays in the stop-pending state.
