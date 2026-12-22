---
"ownsand-agent": patch
---

Retry `EINTR` and `ECONNABORTED` immediately in the guest helper's vsock accept, so a queued connection that resets before accept no longer ends the helper on macOS guests.
