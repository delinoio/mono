---
"ownsand-agent": patch
---

Keep the socket path out of the warning that the guest helper logs when a temporary accept failure, such as running out of file descriptors, makes it retry. The warning still names the operation and the cause, and the helper still retries the accept.
