---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Treat inline WAV audio with a zero-length data chunk as unmeasurable when estimating request usage.
Keep settlement pending when a provider report omits unmeasurable, potentially billable WAV audio.
