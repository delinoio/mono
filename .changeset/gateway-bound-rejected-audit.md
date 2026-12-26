---
"delino-gateway": patch
"@servers/gateway-api": patch
"@apps/delino-docs": patch
---

Limit the stored management audit log: keep only the newest refused and anonymous management calls, and keep the total of refused calls for each action and outcome. Authenticated management actions stay until `AUDIT_TTL`, as before. The installation-wide `audit.list` returns the totals.
