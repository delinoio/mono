---
"ownsand-agent": patch
---

`ownsand-guest` now counts the read expiry sweep's marker removal in the read shutdown wait, admits the marker record of a read preparation atomically with the close fence, and no longer deletes a failed marker record after close, so a stalled marker call gets the two-second read grace and no new marker call starts after the helper closes.
