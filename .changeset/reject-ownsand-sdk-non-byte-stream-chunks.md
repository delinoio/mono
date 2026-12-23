---
"ownsand-sdk": patch
---

Reject a non-`Uint8Array` chunk of a `ReadableStream` source in `writeFile` with a `TypeError` instead of writing an empty or converted file.
