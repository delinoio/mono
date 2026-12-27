---
"@servers/sandcrew-api": patch
---

The daily re-encryption of stored secrets no longer stops at a value that it cannot open. It logs the table and row ID of that value, leaves it unchanged and re-encrypts the other values.
