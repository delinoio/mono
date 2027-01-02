---
"@apps/gateway": patch
"delino-gateway": patch
---

Reject a Shadow comparison bound that does not exist in the browser time zone, such as a time skipped by a forward clock change, before dispatch and explain the local clock gap. Reject a range whose end is not after its start before dispatch.
