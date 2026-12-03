---
"ownsand-api": patch
---

Retry the clear of the update offer after a successful agent update withdrawal when the database fails transiently. The clear still leaves a newer offer in place.
