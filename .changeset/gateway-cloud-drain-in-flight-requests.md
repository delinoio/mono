---
"@servers/gateway-api": patch
---

Keep Gateway Cloud requests that are in flight running for up to 15 seconds after SIGINT or SIGTERM, instead of cancelling them at the signal. Inference that has not reached a provider answers 503 and releases its hold.
