---
"@delino/ownsand-protos": minor
"@servers/ownsand-api": minor
"@apps/ownsand": patch
---

Add `Device.limits_revision`, an ordering token that the control plane increments when it changes the device limits, so the console keeps newer limits that a read observed when a delayed save response arrives.
