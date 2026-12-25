---
"ownsand-cli": patch
---

Reject an API origin with an empty explicit port, such as `http://example.test:` or `http://[::1]:`, in the Go SDK client constructor. It now returns an error that wraps `ErrInvalidBaseURL`, and the CLI reports it as a usage error.
