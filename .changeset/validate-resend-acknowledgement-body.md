---
"@servers/accounts-api": patch
---

Confirm a Resend send only when the whole 2xx response body is one valid JSON object with a nonblank email ID that the sender read to a clean end within a 64 KiB bound. A truncated, padded, oversized or unreadable acknowledgement now leaves acceptance unconfirmed, so the existing same-key recovery applies.
