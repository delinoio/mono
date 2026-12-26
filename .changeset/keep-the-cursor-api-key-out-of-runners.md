---
"@servers/sandrun-api": patch
"@apps/delino-docs": patch
---

Keep the Cursor service account API key out of runner sandboxes. Each Cursor worker now gets a session token that works only for its claim.
