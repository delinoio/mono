---
"ownsand-sdk": patch
---

Keep the signal that `Sandbox.readFile()` was created with. Replacing `options.signal` afterwards no longer detaches the read, and an abort of the original signal rejects it with its exact reason.
