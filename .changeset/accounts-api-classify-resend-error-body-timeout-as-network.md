---
"@servers/accounts-api": patch
---

Log a Resend error response whose body stalls or breaks mid-read as a network failure, or as canceled when the send context ended, instead of a provider failure.
