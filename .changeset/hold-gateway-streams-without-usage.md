---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Keep the reservation of a completed stream that reports no usage, instead of settling it at the admission estimate. Reconcile such a request with `usage.reconcile`, or have chat completion clients set `stream_options.include_usage`.
