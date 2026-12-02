---
"ownsand-agent": patch
---

Verify the backup GUID partition table when a guest disk already has the requested size, so a damaged backup header or entry array fails with a clear error and not later in the guest.
