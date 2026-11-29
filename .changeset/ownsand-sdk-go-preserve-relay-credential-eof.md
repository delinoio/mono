---
"ownsand-cli": patch
---

When the Logto token source returns an error that matches `io.EOF` while opening a relay stream for sandbox exec or file read, the OwnSand CLI reports the credential error. The Go SDK preserves the cause and ends the operation without sending a relay stream request or retrying.
