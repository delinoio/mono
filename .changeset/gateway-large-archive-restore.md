---
"delino-gateway": patch
"@servers/gateway-api": patch
"@apps/delino-docs": patch
---

Restore large workspace archives. `backup.restore` now accepts a request of up to 64 MiB, `backup.create` refuses an archive that a restore cannot accept, and size refusals name the limit.
