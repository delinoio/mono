---
"@servers/ownsand-api": minor
"@delino/ownsand-protos": patch
---

Reset the limits revision to zero on new and existing removed-device tombstones.

If your client discards responses with a lower `Device.limits_revision`, update it before upgrading the server. Treat a `REMOVED` response as newer than any active revision for the same device, even when the cached revision is greater than zero. Compare revisions only between active responses for the same device.
