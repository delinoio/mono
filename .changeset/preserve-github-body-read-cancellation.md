---
"sandrun-api": patch
---

Return the caller's cancellation or deadline error when it interrupts reading a successful GitHub API response body. The partial response is discarded, and other invalid bodies keep the generic error.
