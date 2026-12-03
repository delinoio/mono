---
"sandrun-console": patch
---

Validate the runner profile idle TTL, maximum TTL and maximum queue wait fields as exact decimals from the typed text. A draft such as `1.0010000000000001` minutes now shows the whole-millisecond error instead of rounding to 60060 ms.
