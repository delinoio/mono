---
"sandrun-api": patch
---

Offer a Cursor pending request again during continued admission queue overflow when its earlier admission failed with a retryable error, instead of bypassing it until the overflow ends.
