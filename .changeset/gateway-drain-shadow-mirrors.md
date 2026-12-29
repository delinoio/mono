---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Wait for in-flight shadow mirrors during shutdown. Cancel mirrors that exceed the shutdown window and record their unsettled usage before closing the database.
