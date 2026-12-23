---
"ownsand-sdk": patch
---

Keep the last relay failure, with its Connect code and message, when a recovery back-off wakes at or after the end of the 60-second window. The SDK no longer replaces it with an `AuthorizeRelay got no response within the window` error and starts no further relay call. A caller cancellation at that point still returns the caller's abort reason.
