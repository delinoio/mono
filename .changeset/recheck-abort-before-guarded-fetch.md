---
"sandrun-sdk": patch
---

Recheck the call signal right before the guarded fetch invokes the custom fetch, so a call canceled between the entry check and the queued call rejects with the abort reason and sends no request.
