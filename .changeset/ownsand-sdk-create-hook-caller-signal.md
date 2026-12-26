---
"ownsand-sdk": patch
---

Keep the caller's abort signal that `createSandbox` read when the call started while it waits for an asynchronous `onCreateRequest`. Replacing `signal` on the input in the callback no longer disconnects the create from its original signal.
