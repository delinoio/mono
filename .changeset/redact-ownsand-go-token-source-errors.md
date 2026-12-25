---
"ownsand-sdk": patch
---

The Go SDK now removes a credential from the error text of a failed `TokenSource` call when the callback returns that credential together with its error. Unary and streaming calls both return the redacted text. `errors.Is` still reaches the original error, and the SDK still sends no request and starts no data path recovery for that failure.
