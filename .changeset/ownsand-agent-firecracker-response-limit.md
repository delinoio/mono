---
"ownsand-agent": patch
---

Treat a Firecracker API response that does not end within the 64 KiB read limit as a failed request, so it cannot mark the API ready.
