---
"sandrun-sdk": patch
---

A canceled exec or queue watch stream now settles at once when a custom `fetch` has not yet returned the response headers. Before, the cancellation waited until the custom `fetch` settled. The SDK now rejects the opening request with the abort reason, cancels the body of a late response and ignores a late rejection. It sends no second request.
