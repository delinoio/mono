---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Check the model that a batch input file names against the grants and prices of the key before the batch starts, and record the reported batch usage once. A batch input file must use the `batch` purpose and name one model. Files uploaded earlier must be uploaded again before they can start a batch. Status reads no longer record the usage of a batch again on each poll.
