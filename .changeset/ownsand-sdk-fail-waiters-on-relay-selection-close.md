---
"ownsand-sdk": patch
---

Fail every operation that waits for the shared peer setup with `OwnSandHandleClosedError` when the relay selection logger closes the handle, instead of running it on the relay.
