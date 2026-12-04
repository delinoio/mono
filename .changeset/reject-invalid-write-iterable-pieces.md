---
"ownsand-sdk": patch
---

Reject a `writeFile` iterable piece that is not a `Uint8Array` or an `ArrayBuffer` with a `TypeError` instead of uploading zero bytes for a number piece.
