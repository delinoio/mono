---
"ownsand-sdk": patch
---

Reject exec output and file read chunks with negative offsets or end offsets beyond the signed 64-bit range. The operation fails with `data_loss` before delivering bytes from the invalid chunk or retrying.
