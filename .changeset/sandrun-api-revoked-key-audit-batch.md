---
"@servers/sandrun-api": patch
---

Write the revoked personal API key audit events in one statement during membership cleanup and organization deletion, so the cleanup duration does not grow with the number of keys.
