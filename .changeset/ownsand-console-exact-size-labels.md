---
"@apps/ownsand": patch
---

Round large device memory and snapshot or disk size labels from the exact int64 value, so values above 2^53 show the correct GiB or TiB figure.
