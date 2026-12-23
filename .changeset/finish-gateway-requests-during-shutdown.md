---
"delino-gateway": patch
---

Let requests in progress finish during shutdown. After SIGTERM or SIGINT, `delino-gateway serve` refuses new connections and waits up to 15 seconds, so that healthy requests and streams settle instead of becoming uncertain. Queued requests answer 503. If work remains after the window, the gateway records it as uncertain and exits with status 1.
