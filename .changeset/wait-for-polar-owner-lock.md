---
"@servers/accounts-api": patch
---

Let concurrent subscription starts wait for the Polar owner lock so they can share a replacement checkout after a billing account deletion rolls back.
