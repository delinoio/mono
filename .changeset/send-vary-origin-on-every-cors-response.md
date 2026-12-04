---
"accounts-api": patch
"ownsand-api": patch
"sandrun-api": patch
---

Send `Vary: Origin` on every response, including responses to requests without an allowed origin, so shared caches no longer reuse a response without CORS headers for an allowed origin.
