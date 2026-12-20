---
"@servers/sandrun-api": patch
---

Stop the surplus check from counting an idle runner whose GitHub registration is already removed as spare capacity, so it can no longer remove the only usable runner of a pool.
