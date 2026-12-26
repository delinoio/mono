---
"@servers/sandcrew-api": patch
---

Keep the error text of the agent out of the start failure event and log. The message now holds only the JSON-RPC error code or the failure class.
