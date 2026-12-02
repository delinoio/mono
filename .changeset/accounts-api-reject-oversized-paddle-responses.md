---
"accounts-api": patch
---

Reject a successful Paddle response whose body exceeds the 1 MiB cap with a fixed error, instead of decoding its truncated prefix. Error responses keep their status classification.
