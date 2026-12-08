---
"ownsand-agent": patch
---

Bound the backing array of each kept exec output stream to twice its 8 MiB capacity. Large exec output no longer leaves an over-allocated buffer (about 19 MiB observed) in the device agent and the guest helper.
